package app

// Week 7 integration tests: the store is wired into the real node, REST and
// gRPC read the same committed metadata, and file.added follows the commit.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/rpcfiles"
)

func hexSum(b []byte) string { x := sha256.Sum256(b); return hex.EncodeToString(x[:]) }

// upload sends PUT /v1/files/{name} with the given expected size and hash.
func upload(t *testing.T, base, name string, body []byte, sha string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPut, base+"/v1/files/"+name, bytes.NewReader(body))
	if sha != "" {
		req.Header.Set("X-Content-SHA256", sha)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func catalogue(t *testing.T, base string) []model.FileMetadata {
	t.Helper()
	resp, err := http.Get(base + "/v1/files")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list []model.FileMetadata
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	return list
}

func storageNode(t *testing.T, extra ...string) (base, grpcAddr, data string, stop func()) {
	t.Helper()
	h, g := freeAddr(t), freeAddr(t)
	data = t.TempDir()
	stop = runNode(t, append([]string{"-id=node-a", "-http=" + h, "-grpc=" + g, "-data=" + data, "-max-file-bytes=1024"}, extra...)...)
	return "http://" + h, g, data, stop
}

func TestWeek07_UploadDownloadAndOneCatalogue(t *testing.T) {
	base, grpcAddr, _, stop := storageNode(t)
	defer stop()
	body := []byte("synthetic week 7 file\n")
	code, out := upload(t, base, "notes.txt", body, hexSum(body))
	if code != http.StatusCreated {
		t.Fatalf("upload %d %v", code, out)
	}
	resp, err := http.Get(base + "/v1/files/notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Equal(got, body) || resp.Header.Get("X-Content-SHA256") != hexSum(body) {
		t.Fatal("download differs from upload")
	}
	// REST and gRPC describe the same committed version.
	rest := catalogue(t, base)
	remote, err := rpcfiles.Fetch(context.Background(), grpcAddr, "node-b", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest) != 1 || len(remote.Files) != 1 || rest[0].SHA256 != hexSum(body) || remote.Files[0].GetSha256() != rest[0].SHA256 || remote.Files[0].GetSize() != rest[0].Size {
		t.Fatalf("REST %v and gRPC %v disagree", rest, remote.Files)
	}
	if code, _ := upload(t, base, "notes.txt", []byte("v2"), hexSum([]byte("v2"))); code != http.StatusOK {
		t.Fatalf("replacement %d", code)
	}
	// The Week 6 metadata-only route is closed next to real storage.
	if resp, _ := http.Post(base+"/v1/files", "application/json", bytes.NewReader([]byte(`{}`))); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /v1/files in storage mode: %d", resp.StatusCode)
	}
}

// Every rejected upload leaves no file, no catalogue entry, no temporary
// file and no event. Only the valid upload produces file.added.
func TestWeek07_RejectedUploadsPublishNothing(t *testing.T) {
	base, _, data, stop := storageNode(t)
	defer stop()
	good := []byte("good")
	cases := []struct {
		name string
		body []byte
		sha  string
		want int
	}{
		{".hidden", good, hexSum(good), 400},
		{"..%2f..%2fescape.txt", good, hexSum(good), 400},
		{"CON.txt", good, hexSum(good), 400},
		{"big.bin", bytes.Repeat([]byte("x"), 1025), hexSum(bytes.Repeat([]byte("x"), 1025)), 413},
		{"wrong.txt", good, hexSum([]byte("other")), 422},
		{"nohash.txt", good, "", 400},
	}
	for _, c := range cases {
		if code, out := upload(t, base, c.name, c.body, c.sha); code != c.want {
			t.Errorf("%s: %d %v, want %d", c.name, code, out, c.want)
		}
	}
	if n := len(catalogue(t, base)); n != 0 {
		t.Fatalf("rejected uploads reached the catalogue: %d", n)
	}
	if n := len(getEvents(t, base, KindFileAdded).Events); n != 0 {
		t.Fatalf("rejected uploads published %d events", n)
	}
	if code, _ := upload(t, base, "good.txt", good, hexSum(good)); code != http.StatusCreated {
		t.Fatal("valid upload failed")
	}
	waitFor(t, "one file.added", func() bool { return len(getEvents(t, base, KindFileAdded).Events) == 1 })
	entries, _ := os.ReadDir(filepath.Join(data, "files"))
	if len(entries) != 1 || entries[0].Name() != "good.txt" {
		t.Fatalf("data folder holds %v", entries)
	}
}

// 20 parallel uploads through HTTP: all committed, all catalogued, 20 events.
func TestWeek07_ConcurrentUploadsThroughTheNode(t *testing.T) {
	base, _, _, stop := storageNode(t)
	defer stop()
	var wg sync.WaitGroup
	errs := make(chan string, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			b := []byte(fmt.Sprintf("file number %02d", i))
			if code, out := upload(t, base, fmt.Sprintf("f%02d.txt", i), b, hexSum(b)); code != http.StatusCreated {
				errs <- fmt.Sprintf("%d: %d %v", i, code, out)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
	if n := len(catalogue(t, base)); n != 20 {
		t.Fatalf("catalogue has %d files", n)
	}
	waitFor(t, "20 events", func() bool { return len(getEvents(t, base, KindFileAdded).Events) == 20 })
}
