package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/storage"
)

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func TestRejectsWithoutContactAndKeepsOldFile(t *testing.T) {
	old, body := []byte("old\n"), []byte("new body\n")
	var hits int
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		switch r.URL.Path {
		case "/short":
			w.Header().Set("Content-Length", fmt.Sprint(len(body)))
			w.Write(body[:3])
		case "/long":
			w.Write(append(body, '!'))
		case "/liar":
			w.Header().Set("Content-Length", "2")
			w.Write(body[:2])
		default:
			w.Write(body)
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	dir := t.TempDir()
	s, _ := storage.New(dir, 64)
	s.Put(context.Background(), "f.txt", bytes.NewReader(old), int64(len(old)), digest(old))
	req := Request{AllowedHost: u.Host, Name: "f.txt", Size: int64(len(body)), SHA256: digest(body)}
	for name, mutate := range map[string]func(*Request){
		"userinfo":  func(r *Request) { r.URL = "https://user@" + u.Host + "/" },
		"fragment":  func(r *Request) { r.URL = srv.URL + "/#x" },
		"no host":   func(r *Request) { r.URL = srv.URL + "/"; r.AllowedHost = "" },
		"bad name":  func(r *Request) { r.URL = srv.URL + "/"; r.Name = "../f" },
		"too large": func(r *Request) { r.URL = srv.URL + "/"; r.Size = 65 },
		"bad sha":   func(r *Request) { r.URL = srv.URL + "/"; r.SHA256 = "abc" },
	} {
		r := req
		mutate(&r)
		if _, err := Fetch(context.Background(), srv.Client(), s, r); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if hits != 0 {
		t.Fatalf("server contacted %d times for rejected requests", hits)
	}
	for _, path := range []string{"/short", "/long", "/liar"} {
		r := req
		r.URL = srv.URL + path
		if _, err := Fetch(context.Background(), srv.Client(), s, r); err == nil {
			t.Errorf("%s accepted", path)
		}
		got, _ := os.ReadFile(filepath.Join(dir, "f.txt"))
		if !bytes.Equal(got, old) {
			t.Fatalf("%s replaced the committed file", path)
		}
	}
	if m, _ := filepath.Glob(filepath.Join(dir, storage.TempPrefix+"*")); len(m) != 0 {
		t.Fatalf("temporary files left: %v", m)
	}
}

func TestCancelledTransferIsBounded(t *testing.T) {
	stop := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.Write([]byte("par"))
		w.(http.Flusher).Flush()
		select {
		case <-stop:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(stop)
	u, _ := url.Parse(srv.URL)
	s, _ := storage.New(t.TempDir(), 1024)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Fetch(ctx, srv.Client(), s, Request{URL: srv.URL + "/", AllowedHost: u.Host, Name: "p.txt", Size: 100, SHA256: digest(make([]byte, 100))})
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("err=%v after %s", err, time.Since(start))
	}
	if _, ok := s.Get("p.txt"); ok {
		t.Fatal("partial file advertised")
	}
	// The caller's client is not modified.
	c := srv.Client()
	_, _ = Fetch(context.Background(), c, s, Request{URL: srv.URL + "/", AllowedHost: "x:1", Name: "p.txt", Size: 1, SHA256: digest([]byte("x"))})
	if c.CheckRedirect != nil {
		t.Fatal("shared client mutated")
	}
}
