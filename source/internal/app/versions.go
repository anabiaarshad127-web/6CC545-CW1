package app

// Week 10: the versioned catalogue. Each committed file has a logical
// version and the ID of the node that wrote it. A local write takes a
// version one above everything this node has observed (a persisted
// Lamport-style counter); wall-clock time is never used for ordering.
//
// Ownership rule: every change to a name, local or remote, holds that name's
// lock from the final version check until both the bytes (Store.Put) and the
// version record are committed. A remote proposal is re-checked while the
// lock is held, so a slow download can never overwrite a newer version that
// arrived meanwhile. No global lock is held during network I/O.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"example.edu/6cc545/cw1/internal/storage"
	"example.edu/6cc545/cw1/internal/syncstate"
)

// quarantined records an equivocation: the same writer and version with
// different content. Neither copy is installed from the remote side; the
// local committed file is kept and the evidence is exposed in /v1/sync.
type quarantined struct {
	Name   string              `json:"name"`
	Peer   string              `json:"peer"`
	Local  syncstate.Versioned `json:"local"`
	Remote syncstate.Versioned `json:"remote"`
	Unix   int64               `json:"unix"`
}

type versionFile struct {
	NodeID     string                `json:"node_id"`
	Clock      uint64                `json:"clock"`
	Files      []syncstate.Versioned `json:"files"`
	Quarantine []quarantined         `json:"quarantine"`
}

const maxQuarantine = 256

type versionBook struct {
	self, path string
	names      nameLocks

	mu         sync.Mutex // guards the fields below; held only for memory and the state file
	clock      uint64
	entries    map[string]syncstate.Versioned
	quarantine map[string]quarantined
}

// loadVersionBook reads versions.json (absent on a first start) and lines it
// up with the files the store recovered: a stored file whose size and digest
// match its record keeps its version; a stored file without a matching record
// (written before Week 10, or committed just before a crash) becomes a new
// local version; a record without a stored file is dropped.
func loadVersionBook(dataDir, self string, stored []storage.Metadata) (*versionBook, error) {
	b := &versionBook{self: self, path: filepath.Join(stateDir(dataDir), "versions.json"),
		entries: map[string]syncstate.Versioned{}, quarantine: map[string]quarantined{}}
	var vf versionFile
	switch err := readJSON(b.path, &vf); {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	case vf.NodeID != self:
		return nil, fmt.Errorf("%s belongs to %q", b.path, vf.NodeID)
	}
	b.clock = vf.Clock
	saved := map[string]syncstate.Versioned{}
	for _, v := range vf.Files {
		if err := v.Validate(); err != nil {
			return nil, fmt.Errorf("%s: %w", b.path, err)
		}
		if v.Version > b.clock {
			return nil, fmt.Errorf("%s: version %d above the saved clock %d", b.path, v.Version, b.clock)
		}
		saved[v.Name] = v
	}
	for _, q := range vf.Quarantine {
		if len(b.quarantine) < maxQuarantine {
			b.quarantine[q.Name] = q
		}
	}
	for _, m := range stored {
		if v, ok := saved[m.Name]; ok && v.Size == m.Size && v.SHA256 == m.SHA256 {
			b.entries[m.Name] = v
			continue
		}
		next, err := syncstate.NextVersion(b.clock)
		if err != nil {
			return nil, err
		}
		b.clock = next
		b.entries[m.Name] = syncstate.Versioned{Metadata: m, Version: next, WriterID: self}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.persistLocked(); err != nil {
		return nil, fmt.Errorf("persist versions: %w", err)
	}
	return b, nil
}

func (b *versionBook) persistLocked() error {
	vf := versionFile{NodeID: b.self, Clock: b.clock, Files: b.snapshotLocked(), Quarantine: []quarantined{}}
	for _, q := range b.quarantine {
		vf.Quarantine = append(vf.Quarantine, q)
	}
	sort.Slice(vf.Quarantine, func(i, j int) bool { return vf.Quarantine[i].Name < vf.Quarantine[j].Name })
	return writeJSONAtomic(b.path, vf)
}

func (b *versionBook) snapshotLocked() []syncstate.Versioned {
	out := make([]syncstate.Versioned, 0, len(b.entries))
	for _, v := range b.entries {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// snapshot is a detached, name-sorted copy of the versioned catalogue.
func (b *versionBook) snapshot() []syncstate.Versioned {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.snapshotLocked()
}

func (b *versionBook) get(name string) (syncstate.Versioned, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.entries[name]
	return v, ok
}

func (b *versionBook) status() map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	q := make([]quarantined, 0, len(b.quarantine))
	for _, x := range b.quarantine {
		q = append(q, x)
	}
	sort.Slice(q, func(i, j int) bool { return q[i].Name < q[j].Name })
	return map[string]any{"node_id": b.self, "clock": b.clock, "files": b.snapshotLocked(), "quarantine": q}
}

// localCommit stores a client upload under the name lock and gives it the
// next logical version. put performs Store.Put.
func (b *versionBook) localCommit(ctx context.Context, name string, put func() (storage.Metadata, error)) (syncstate.Versioned, error) {
	release, err := b.names.lock(ctx, name)
	if err != nil {
		return syncstate.Versioned{}, err
	}
	defer release()
	b.mu.Lock()
	next, err := syncstate.NextVersion(b.clock)
	b.mu.Unlock()
	if err != nil {
		return syncstate.Versioned{}, err // refused before any byte is written
	}
	m, err := put()
	if err != nil {
		return syncstate.Versioned{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.clock >= next { // a remote version was observed meanwhile
		if next, err = syncstate.NextVersion(b.clock); err != nil {
			return syncstate.Versioned{}, err
		}
	}
	b.clock = next
	v := syncstate.Versioned{Metadata: m, Version: next, WriterID: b.self}
	b.entries[name] = v
	delete(b.quarantine, name) // a new local version supersedes the disputed one
	if err := b.persistLocked(); err != nil {
		return v, fmt.Errorf("persist version: %w", err)
	}
	return v, nil
}

// errNotWinner: the proposal no longer beats the current version.
var errNotWinner = errors.New("proposal is not newer than the committed version")

// remoteCommit installs a remote winner. Under the name lock it re-reads the
// current version and drops a proposal that no longer wins; only then does
// fetch (transfer.Fetch, which commits through Store.Put) run, and the
// version record is installed after the bytes exist. On any failure the
// previous file and version stay as they were.
func (b *versionBook) remoteCommit(ctx context.Context, peer string, v syncstate.Versioned, fetch func(context.Context) (storage.Metadata, error)) error {
	if err := v.Validate(); err != nil {
		return err
	}
	release, err := b.names.lock(ctx, v.Name)
	if err != nil {
		return err
	}
	defer release()
	if err := b.check(peer, v); err != nil {
		return err
	}
	m, err := fetch(ctx)
	if err != nil {
		return err
	}
	if m.Size != v.Size || m.SHA256 != v.SHA256 {
		return fmt.Errorf("%w: committed metadata differs from the proposal", storage.ErrIntegrity)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.entries[v.Name] = v
	if v.Version > b.clock {
		b.clock = v.Version
	}
	return b.persistLocked()
}

// check compares a proposal with the current version (name lock held).
func (b *versionBook) check(peer string, v syncstate.Versioned) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	cur, ok := b.entries[v.Name]
	if !ok {
		return nil
	}
	c, err := syncstate.Compare(v, cur)
	if errors.Is(err, syncstate.ErrEquivocation) {
		b.quarantineLocked(peer, cur, v)
		return err
	}
	if err != nil {
		return err
	}
	if c <= 0 {
		return errNotWinner
	}
	return nil
}

// recordConflict stores an equivocation found by the planner.
func (b *versionBook) recordConflict(peer string, c syncstate.Conflict) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.quarantineLocked(peer, c.Local, c.Remote)
}

func (b *versionBook) quarantineLocked(peer string, local, remote syncstate.Versioned) {
	if q, ok := b.quarantine[remote.Name]; ok && q.Remote == remote && q.Local == local {
		return // already recorded; no repeated writes
	}
	if _, ok := b.quarantine[remote.Name]; !ok && len(b.quarantine) >= maxQuarantine {
		return
	}
	b.quarantine[remote.Name] = quarantined{Name: remote.Name, Peer: peer, Local: local, Remote: remote, Unix: time.Now().Unix()}
	_ = b.persistLocked()
}

// nameLocks is a per-name lock whose waiters give up when their context ends.
type nameLocks struct {
	mu sync.Mutex
	m  map[string]*nameLock
}

type nameLock struct {
	ch   chan struct{}
	refs int
}

func (l *nameLocks) lock(ctx context.Context, name string) (func(), error) {
	l.mu.Lock()
	if l.m == nil {
		l.m = map[string]*nameLock{}
	}
	e := l.m[name]
	if e == nil {
		e = &nameLock{ch: make(chan struct{}, 1)}
		l.m[name] = e
	}
	e.refs++
	l.mu.Unlock()
	drop := func() {
		l.mu.Lock()
		if e.refs--; e.refs == 0 {
			delete(l.m, name)
		}
		l.mu.Unlock()
	}
	select {
	case e.ch <- struct{}{}:
		return func() { <-e.ch; drop() }, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}
