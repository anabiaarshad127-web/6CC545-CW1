// Package storage is an assessed single-process local file store wireframe.
//
// Invariant (Week 7): a successful Open returns content and metadata of one
// committed version; incomplete writes are never visible or listed; a failed
// write leaves the previous committed version intact and removes its
// temporary file; each root has exactly one owning process.
//
// Locking: mu protects the files map and the final rename. Put streams and
// verifies into a private temporary file WITHOUT holding mu, then takes the
// write lock only for the rename and the map update. Open takes the read lock
// while it opens the file and copies its metadata, so the open file handle and
// the metadata always belong to the same version. On Linux an open handle
// keeps reading the version it opened even after a later rename replaces the
// name; that is the reader ownership strategy tested on the lab platform.
package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

var ErrNotImplemented = errors.New("TODO W07: storage not implemented")
var ErrInvalidName = errors.New("invalid portable file name")
var ErrIntegrity = errors.New("size or SHA-256 mismatch")
var ErrTooLarge = errors.New("file exceeds configured limit")

// ErrInvalidClaim reports a malformed expected size or digest.
var ErrInvalidClaim = errors.New("invalid expected size or SHA-256")

// TempPrefix marks private temporary files. ValidateName rejects every name
// that starts with a dot, so a temporary file can never be a committed name.
const TempPrefix = ".tmp-"

type Metadata struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}
type Store struct {
	mu       sync.RWMutex
	root     string
	maxBytes int64
	files    map[string]Metadata
}

// New is supplied directory allocation, not a persistence/recovery implementation.
// The directory must be owned exclusively by this process and not attacker-writable.
// Task 8.6 adds recovery of committed files after a restart.
func New(root string, maxBytes int64) (*Store, error) {
	if root == "" || maxBytes < 1 {
		return nil, errors.New("root and positive maxBytes required")
	}
	abs, e := filepath.Abs(root)
	if e != nil {
		return nil, e
	}
	if e = os.MkdirAll(abs, 0700); e != nil {
		return nil, e
	}
	info, e := os.Lstat(abs)
	if e != nil {
		return nil, e
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("root must be a directory, not a symlink")
	}
	return &Store{root: abs, maxBytes: maxBytes, files: make(map[string]Metadata)}, nil
}

// reserved holds Windows device names; they are rejected with any extension.
var reserved = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true}

func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// ValidateName accepts 1..128 ASCII letters, digits, '.', '_' and '-', starting
// with a letter or digit, without "..", without a trailing dot and without a
// Windows reserved basename. Invalid names are rejected, never rewritten.
func ValidateName(name string) error {
	if len(name) < 1 || len(name) > 128 || !isAlnum(name[0]) || name[len(name)-1] == '.' || strings.Contains(name, "..") {
		return ErrInvalidName
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !isAlnum(c) && c != '.' && c != '_' && c != '-' {
			return ErrInvalidName
		}
	}
	base := name
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	if reserved[strings.ToUpper(base)] {
		return ErrInvalidName
	}
	return nil
}

// ValidSHA256 reports whether s is 64 lowercase hexadecimal characters.
func ValidSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// MaxBytes returns the configured size limit.
func (s *Store) MaxBytes() int64 { return s.maxBytes }

// Put stores exactly size bytes from r whose SHA-256 is sha. The size and
// digest are expectations: they are checked against the bytes that actually
// arrive, and nothing is committed unless both match. A short body, extra
// bytes, a digest mismatch, a reader error or cancellation leave the previous
// version untouched and the temporary file removed.
//
// A generic io.Reader can block in Read without seeing ctx; network callers
// must give the reader its own deadline (HTTP server timeouts, a request
// context on a client response body).
func (s *Store) Put(ctx context.Context, name string, r io.Reader, size int64, sha string) (Metadata, error) {
	if err := ValidateName(name); err != nil {
		return Metadata{}, err
	}
	if size < 0 || !ValidSHA256(sha) {
		return Metadata{}, ErrInvalidClaim
	}
	if size > s.maxBytes {
		return Metadata{}, ErrTooLarge
	}
	if err := ctx.Err(); err != nil {
		return Metadata{}, err
	}
	tmp, err := os.CreateTemp(s.root, TempPrefix+"*")
	if err != nil {
		return Metadata{}, fmt.Errorf("create temporary file: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()

	// Read at most size+1 bytes so one extra byte is detected without
	// reading an unbounded body.
	h := sha256.New()
	src := io.LimitReader(r, size+1)
	buf := make([]byte, 32<<10)
	var n int64
	for {
		if err := ctx.Err(); err != nil {
			return Metadata{}, err
		}
		k, rerr := src.Read(buf)
		if k > 0 {
			n += int64(k)
			if n > size {
				return Metadata{}, fmt.Errorf("%w: more than the expected %d bytes", ErrIntegrity, size)
			}
			h.Write(buf[:k])
			if _, err := tmp.Write(buf[:k]); err != nil {
				return Metadata{}, fmt.Errorf("write temporary file: %w", err)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return Metadata{}, fmt.Errorf("read source: %w", rerr)
		}
	}
	if n != size {
		return Metadata{}, fmt.Errorf("%w: received %d of %d bytes", ErrIntegrity, n, size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sha {
		return Metadata{}, fmt.Errorf("%w: SHA-256 differs from the expected value", ErrIntegrity)
	}
	if err := tmp.Sync(); err != nil {
		return Metadata{}, fmt.Errorf("flush temporary file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return Metadata{}, fmt.Errorf("close temporary file: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return Metadata{}, err // last cancellation point before the commit
	}

	m := Metadata{Name: name, Size: size, SHA256: sha}
	s.mu.Lock()
	err = os.Rename(tmp.Name(), filepath.Join(s.root, name))
	if err == nil {
		s.files[name] = m
		committed = true
	}
	s.mu.Unlock()
	if err != nil {
		return Metadata{}, fmt.Errorf("commit: %w", err)
	}
	syncDir(s.root) // best effort: makes the rename itself durable on Linux
	return m, nil
}

// syncDir flushes a directory entry change. Errors are ignored: atomic
// visibility does not depend on it, only crash durability does.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// Open returns the committed content and its metadata as one version. The
// caller must close the reader.
func (s *Store) Open(name string) (io.ReadCloser, Metadata, error) {
	if err := ValidateName(name); err != nil {
		return nil, Metadata{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.files[name]
	if !ok {
		return nil, Metadata{}, fmt.Errorf("%s: %w", name, os.ErrNotExist)
	}
	f, err := os.Open(filepath.Join(s.root, name))
	if err != nil {
		return nil, Metadata{}, err
	}
	return f, m, nil
}

// Get returns the committed metadata for one name.
func (s *Store) Get(name string) (Metadata, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.files[name]
	return m, ok
}

// Snapshot returns a detached, name-sorted copy of committed metadata only.
func (s *Store) Snapshot() ([]Metadata, error) {
	s.mu.RLock()
	out := make([]Metadata, 0, len(s.files))
	for _, m := range s.files {
		out = append(out, m)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Recover rebuilds the committed metadata after a restart (Week 8, Task 8.6).
// Leftover private temporary files are removed. Only regular files with a
// valid name and a size within the limit are indexed, and each is re-hashed:
// validity is never inferred from the name. Symlinks, directories and other
// entries are skipped and never followed. Recover replaces the index only
// after the whole scan succeeds.
func (s *Store) Recover(ctx context.Context) error {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return err
	}
	files := make(map[string]Metadata, len(entries))
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := e.Name()
		path := filepath.Join(s.root, name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue // symlinks, directories and devices are not store files
		}
		if strings.HasPrefix(name, TempPrefix) {
			_ = os.Remove(path) // abandoned by a crash before commit
			continue
		}
		if ValidateName(name) != nil || info.Size() > s.maxBytes {
			continue
		}
		m, err := hashFile(ctx, path, name)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		files[name] = m
	}
	s.mu.Lock()
	s.files = files
	s.mu.Unlock()
	return nil
}

func hashFile(ctx context.Context, path, name string) (Metadata, error) {
	f, err := os.Open(path)
	if err != nil {
		return Metadata{}, err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 32<<10)
	var n int64
	for {
		if err := ctx.Err(); err != nil {
			return Metadata{}, err
		}
		k, rerr := f.Read(buf)
		h.Write(buf[:k])
		n += int64(k)
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return Metadata{}, rerr
		}
	}
	return Metadata{Name: name, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}
