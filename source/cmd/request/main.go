package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

func fail(e error) { fmt.Fprintln(os.Stderr, e); os.Exit(1) }

func main() {
	url := flag.String("url", "http://127.0.0.1:8081/healthz", "target URL")
	method := flag.String("method", "GET", "HTTP method")
	file := flag.String("file", "", "request body file")
	media := flag.String("type", "application/json", "request media type")
	expect := flag.Int("expect", 200, "expected HTTP status; mismatch exits nonzero")
	// Week 9: HTTPS and bearer tokens. The token is read from a file or the
	// CW2_TOKEN environment variable so it never appears in the command line,
	// shell history or saved evidence; it is never printed.
	ca := flag.String("ca", "", "Week 9: PEM CA bundle to trust for https URLs")
	cert := flag.String("cert", "", "Week 9: client certificate (peer listener tests)")
	key := flag.String("key", "", "Week 9: client private key (with -cert)")
	tokenFile := flag.String("token-file", "", "Week 9: file holding a bearer token (or set CW2_TOKEN)")
	var headers []string
	flag.Func("header", "extra request header Name: value (repeatable)", func(v string) error { headers = append(headers, v); return nil })
	flag.Parse()
	var b []byte
	var e error
	if *file != "" {
		b, e = os.ReadFile(*file)
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
	}
	r, e := http.NewRequest(*method, *url, bytes.NewReader(b))
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	if *file != "" {
		r.Header.Set("Content-Type", *media)
	}
	for _, h := range headers {
		k, v, ok := strings.Cut(h, ":")
		if !ok || strings.TrimSpace(k) == "" {
			fail(fmt.Errorf("invalid -header %q", h))
		}
		r.Header.Set(strings.TrimSpace(k), strings.TrimSpace(v))
	}
	token := os.Getenv("CW2_TOKEN")
	if *tokenFile != "" {
		t, err := os.ReadFile(*tokenFile)
		if err != nil {
			fail(err)
		}
		token = string(t)
	}
	if token = strings.TrimSpace(token); token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	tr := &http.Transport{}
	if *ca != "" || *cert != "" {
		cfg := &tls.Config{MinVersion: tls.VersionTLS13}
		if *ca != "" {
			pem, err := os.ReadFile(*ca)
			if err != nil {
				fail(err)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pem) {
				fail(fmt.Errorf("no certificate in %s", *ca))
			}
			cfg.RootCAs = pool
		}
		if *cert != "" {
			pair, err := tls.LoadX509KeyPair(*cert, *key)
			if err != nil {
				fail(err)
			}
			cfg.Certificates = []tls.Certificate{pair}
		}
		tr.TLSClientConfig = cfg
	}
	resp, e := (&http.Client{Timeout: 3 * time.Second, Transport: tr}).Do(r)
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	defer resp.Body.Close()
	data, e := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if e != nil || len(data) > 1<<20 {
		fmt.Fprintln(os.Stderr, "response unreadable or too large")
		os.Exit(1)
	}
	fmt.Printf("HTTP %d\nContent-Type: %s\n%s", resp.StatusCode, resp.Header.Get("Content-Type"), data)
	if resp.StatusCode != *expect {
		fmt.Fprintf(os.Stderr, "expected %d\n", *expect)
		os.Exit(1)
	}
}
