package storage

// Week 7 tests added to the supplied contract tests. Ordinary suite.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func sum(b []byte) string { x := sha256.Sum256(b); return hex.EncodeToString(x[:]) }

func newStore(t *testing.T, max int64) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := New(dir, max)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func put(s *Store, name string, b []byte) (Metadata, error) {
	return s.Put(context.Background(), name, bytes.NewReader(b), int64(len(b)), sum(b))
}

func read(t *testing.T, s *Store, name string) ([]byte, Metadata) {
	t.Helper()
	r, m, err := s.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b, m
}

// onlyCommitted fails if anything other than the expected committed names is
// in the root (for example a leaked temporary file).
func onlyCommitted(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, ",") != strings.Join(names, ",") {
		t.Fatalf("storage root holds %v, want %v", got, names)
	}
}

type failingReader struct{ n int }

func (f *failingReader) Read(p []byte) (int, error) {
	if f.n <= 0 {
		return 0, errors.New("connection reset by peer")
	}
	k := copy(p, bytes.Repeat([]byte("x"), min(len(p), f.n)))
	f.n -= k
	return k, nil
}

// cancelReader cancels the context after the first chunk, as a client
// disconnect would during an upload.
type cancelReader struct {
	cancel func()
	sent   bool
}

func (c *cancelReader) Read(p []byte) (int, error) {
	if c.sent {
		return 0, io.EOF
	}
	c.sent = true
	c.cancel()
	return copy(p, "partial"), nil
}

// Each bad upload fails without replacing the previous version, and the
// directory holds only the committed file afterwards.
func TestWeek07_FailedWritesPreservePreviousVersion(t *testing.T) {
	s, dir := newStore(t, 64)
	old := []byte("version one\n")
	if _, err := put(s, "notes.txt", old); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cases := []struct {
		name string
		r    io.Reader
		size int64
		sha  string
		want error
	}{
		{"short body", strings.NewReader("short"), 10, sum([]byte("short")), ErrIntegrity},
		{"one extra byte", strings.NewReader("abcd" + "X"), 4, sum([]byte("abcd")), ErrIntegrity},
		{"corrupted body", strings.NewReader("abcX"), 4, sum([]byte("abcd")), ErrIntegrity},
		{"reader error", &failingReader{n: 20}, 50, sum([]byte("x")), nil},
		{"cancelled during copy", &cancelReader{cancel: cancel}, 7, sum([]byte("partial")), context.Canceled},
		{"over the limit", strings.NewReader("x"), 65, sum([]byte("x")), ErrTooLarge},
		{"negative size", strings.NewReader(""), -1, sum(nil), ErrInvalidClaim},
		{"uppercase digest", strings.NewReader("abcd"), 4, strings.ToUpper(sum([]byte("abcd"))), ErrInvalidClaim},
		{"short digest", strings.NewReader("abcd"), 4, "abc", ErrInvalidClaim},
	}
	for _, c := range cases {
		reqCtx := context.Background()
		if c.name == "cancelled during copy" {
			reqCtx = ctx
		}
		_, err := s.Put(reqCtx, "notes.txt", c.r, c.size, c.sha)
		if err == nil || (c.want != nil && !errors.Is(err, c.want)) {
			t.Errorf("%s: err=%v want %v", c.name, err, c.want)
		}
		if got, m := read(t, s, "notes.txt"); !bytes.Equal(got, old) || m.SHA256 != sum(old) {
			t.Fatalf("%s replaced the committed version", c.name)
		}
	}
	onlyCommitted(t, dir, "notes.txt")
}

func TestWeek07_ZeroByteFileHasARealDigest(t *testing.T) {
	s, _ := newStore(t, 64)
	m, err := put(s, "empty.txt", nil)
	if err != nil || m.Size != 0 || m.SHA256 != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatalf("zero-byte file: %+v %v", m, err)
	}
	if _, err := s.Put(context.Background(), "empty2.txt", strings.NewReader(""), 0, ""); !errors.Is(err, ErrInvalidClaim) {
		t.Fatalf("empty digest string accepted: %v", err)
	}
}

// Names are checked on every path: write, read, and they never reach the
// file system when invalid.
func TestWeek07_UnsafeNamesOnEveryPath(t *testing.T) {
	s, dir := newStore(t, 64)
	for _, n := range []string{"../outside.txt", "/etc/passwd", "a/b", ".tmp-x", "nul", "LPT9.log", strings.Repeat("a", 129), "café.txt"} {
		if _, err := put(s, n, []byte("x")); !errors.Is(err, ErrInvalidName) {
			t.Errorf("put %q: %v", n, err)
		}
		if _, _, err := s.Open(n); !errors.Is(err, ErrInvalidName) {
			t.Errorf("open %q: %v", n, err)
		}
	}
	onlyCommitted(t, dir)
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "outside.txt")); !os.IsNotExist(err) {
		t.Fatal("traversal wrote outside the root")
	}
}

// A reader that opened version 1 keeps reading version 1 while a writer
// replaces the name (Linux open-file semantics; the lab platform).
func TestWeek07_OpenReaderKeepsItsVersion(t *testing.T) {
	s, _ := newStore(t, 1<<20)
	v1 := bytes.Repeat([]byte("1"), 100000)
	v2 := bytes.Repeat([]byte("2"), 50000)
	put(s, "big.bin", v1)
	r, m, err := s.Open("big.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := put(s, "big.bin", v2); err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if !bytes.Equal(got, v1) || m.SHA256 != sum(v1) {
		t.Fatal("reader saw a mixture or the new version")
	}
	if got, m := read(t, s, "big.bin"); !bytes.Equal(got, v2) || m.SHA256 != sum(v2) {
		t.Fatal("new reader does not see version 2")
	}
}

// 8 writers replace one name and write their own names while 8 readers read
// the shared name. Every read must match one complete version, and its
// metadata must describe the bytes read.
func TestWeek07_ConcurrentReadersAndWriters(t *testing.T) {
	s, dir := newStore(t, 1<<20)
	versions := map[string]bool{}
	var bodies [][]byte
	for w := 0; w < 8; w++ {
		b := bytes.Repeat([]byte{byte('A' + w)}, 64<<10)
		bodies = append(bodies, b)
		versions[sum(b)] = true
	}
	put(s, "shared.bin", bodies[0])
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, 1000)
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			<-start
			for i := 0; i < 20; i++ {
				if _, err := put(s, "shared.bin", bodies[w]); err != nil {
					errs <- err
				}
				if _, err := put(s, fmt.Sprintf("own-%d.bin", w), bodies[w][:1024+i]); err != nil {
					errs <- err
				}
			}
		}(w)
	}
	for r := 0; r < 8; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < 50; i++ {
				rc, m, err := s.Open("shared.bin")
				if err != nil {
					errs <- err
					continue
				}
				b, err := io.ReadAll(rc)
				rc.Close()
				if err != nil || int64(len(b)) != m.Size || sum(b) != m.SHA256 || !versions[sum(b)] {
					errs <- fmt.Errorf("read %d bytes that do not match one committed version", len(b))
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	list, _ := s.Snapshot()
	if len(list) != 9 {
		t.Fatalf("snapshot has %d entries, want 9", len(list))
	}
	for _, m := range list {
		b, _ := os.ReadFile(filepath.Join(dir, m.Name))
		if sum(b) != m.SHA256 || int64(len(b)) != m.Size {
			t.Fatalf("index and disk disagree for %s", m.Name)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 9 {
		t.Fatalf("%d entries on disk, want 9 (temporary files leaked?)", len(entries))
	}
}

// A cancelled upload does not leave the commit lock held: the next write
// and read proceed at once.
func TestWeek07_CancellationReleasesTheStore(t *testing.T) {
	s, _ := newStore(t, 1024)
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := s.Put(ctx, "a.txt", &cancelReader{cancel: cancel}, 7, sum([]byte("partial"))); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		put(s, "a.txt", []byte("after"))
		s.Snapshot()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("store still blocked after a cancelled upload")
	}
	if got, _ := read(t, s, "a.txt"); string(got) != "after" {
		t.Fatalf("got %q", got)
	}
}

func BenchmarkPut64KiB(b *testing.B) {
	s, _ := New(b.TempDir(), 1<<20)
	body := bytes.Repeat([]byte("p"), 64<<10)
	h := sum(body)
	b.SetBytes(int64(len(body)))
	for i := 0; i < b.N; i++ {
		if _, err := s.Put(context.Background(), "bench.bin", bytes.NewReader(body), int64(len(body)), h); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParallelOpenRead64KiB(b *testing.B) {
	s, _ := New(b.TempDir(), 1<<20)
	body := bytes.Repeat([]byte("p"), 64<<10)
	s.Put(context.Background(), "bench.bin", bytes.NewReader(body), int64(len(body)), sum(body))
	b.SetBytes(int64(len(body)))
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			r, _, err := s.Open("bench.bin")
			if err != nil {
				b.Fatal(err)
			}
			io.Copy(io.Discard, r)
			r.Close()
		}
	})
}

// Week 8: Recover rebuilds the index from committed files only. A leftover
// temporary file is removed; a symlink (here to a file outside the root), a
// directory, an invalid name and an oversized file are not indexed.
func TestWeek08_RecoverAfterRestart(t *testing.T) {
	s, dir := newStore(t, 64)
	put(s, "keep.txt", []byte("committed"))
	outside := filepath.Join(t.TempDir(), "secret.txt")
	os.WriteFile(outside, []byte("outside the root"), 0600)
	os.Symlink(outside, filepath.Join(dir, "link.txt"))
	os.WriteFile(filepath.Join(dir, TempPrefix+"crash123"), []byte("partial"), 0600)
	os.Mkdir(filepath.Join(dir, "subdir"), 0700)
	os.WriteFile(filepath.Join(dir, "BAD NAME.txt"), []byte("x"), 0600)
	os.WriteFile(filepath.Join(dir, "huge.bin"), bytes.Repeat([]byte("x"), 65), 0600)

	s2, err := New(dir, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	list, _ := s2.Snapshot()
	if len(list) != 1 || list[0].Name != "keep.txt" || list[0].SHA256 != sum([]byte("committed")) {
		t.Fatalf("recovered %v", list)
	}
	if _, err := os.Lstat(filepath.Join(dir, TempPrefix+"crash123")); !os.IsNotExist(err) {
		t.Fatal("abandoned temporary file not removed")
	}
	if _, _, err := s2.Open("link.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("symlink served: %v", err)
	}
	if b, _ := os.ReadFile(outside); string(b) != "outside the root" {
		t.Fatal("recovery touched a file outside the root")
	}
}

// Recover hashes the bytes on disk, so a file changed while the node was
// stopped is listed with its real digest, never the old one.
func TestWeek08_RecoverHashesActualContent(t *testing.T) {
	s, dir := newStore(t, 64)
	put(s, "a.txt", []byte("original"))
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("edited while stopped"), 0600)
	s2, _ := New(dir, 64)
	s2.Recover(context.Background())
	if m, _ := s2.Get("a.txt"); m.SHA256 != sum([]byte("edited while stopped")) {
		t.Fatalf("recovered stale digest %+v", m)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s2.Recover(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled recovery: %v", err)
	}
}
