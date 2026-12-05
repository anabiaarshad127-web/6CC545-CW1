package membership

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"example.edu/6cc545/cw1/internal/config"
)

var ErrNotImplemented = errors.New("TODO W10: membership not implemented")
var ErrReplay = errors.New("stale incarnation or sequence")
var ErrIdentity = errors.New("advertised identity differs from authenticated transport")
var ErrCapacity = errors.New("peer watermark capacity reached")

type Announcement struct {
	ID          string `json:"id"`
	Address     string `json:"address"`
	Incarnation uint64 `json:"incarnation"`
	Sequence    uint64 `json:"sequence"`
}
type Peer struct {
	Announcement
	LastSeen time.Time `json:"-"`
}
type Table struct {
	mu         sync.RWMutex
	max        int
	ttl        time.Duration
	peers      map[string]Peer
	watermarks map[string][2]uint64
}

func New(max int, ttl time.Duration) (*Table, error) {
	if max < 1 || max > 128 || ttl <= 0 {
		return nil, errors.New("max 1..128 and positive TTL required")
	}
	return &Table{max: max, ttl: ttl, peers: make(map[string]Peer), watermarks: make(map[string][2]uint64)}, nil
}

// Bounds for one announcement.
const MaxIDLen = 32

var ErrInvalid = errors.New("invalid announcement")

// ValidAddress is the rule for Announcement.Address: the https URL of the
// peer's mutual-TLS listener (https://host:port, no path, user or query). It
// can be replaced before the table is used; it is read under no lock.
var ValidAddress = func(s string) bool { return config.ValidAdvertisedURL(s, "https") }

func newer(inc, seq uint64, wm [2]uint64) bool {
	return inc > wm[0] || (inc == wm[0] && seq > wm[1])
}

// Accept records a fresh announcement whose ID the transport has already
// authenticated. Checks run in this order so that a rejected message changes
// nothing: identity binding, field validation, replay (against durable
// watermarks, which survive expiry), capacity. Only an accepted message
// refreshes LastSeen (local receive time; the sender's clock is not used).
func (t *Table) Accept(a Announcement, authenticatedID string, now time.Time) error {
	if authenticatedID == "" || a.ID != authenticatedID {
		return ErrIdentity
	}
	if !config.ValidID(a.ID) || len(a.ID) > MaxIDLen || !ValidAddress(a.Address) || a.Incarnation == 0 || a.Sequence == 0 {
		return ErrInvalid
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	wm, known := t.watermarks[a.ID]
	if known && !newer(a.Incarnation, a.Sequence, wm) {
		return ErrReplay
	}
	if !known && len(t.watermarks) >= t.max {
		return ErrCapacity
	}
	t.watermarks[a.ID] = [2]uint64{a.Incarnation, a.Sequence}
	t.peers[a.ID] = Peer{Announcement: a, LastSeen: now}
	return nil
}

// Expire removes live entries not refreshed for ttl and returns their IDs,
// sorted. Watermarks are kept, so an old announcement cannot revive a peer.
func (t *Table) Expire(now time.Time) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []string
	for id, p := range t.peers {
		if now.Sub(p.LastSeen) >= t.ttl {
			delete(t.peers, id)
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// Snapshot returns a detached, ID-sorted copy of the live peers.
func (t *Table) Snapshot() []Peer {
	t.mu.RLock()
	out := make([]Peer, 0, len(t.peers))
	for _, p := range t.peers {
		out = append(out, p)
	}
	t.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Get returns one live peer.
func (t *Table) Get(id string) (Peer, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	p, ok := t.peers[id]
	return p, ok
}

// Watermarks returns a detached copy for durable checkpointing.
func (t *Table) Watermarks() map[string][2]uint64 {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make(map[string][2]uint64, len(t.watermarks))
	for id, w := range t.watermarks {
		out[id] = w
	}
	return out
}

// Restore loads durable watermarks before any network traffic. The input is
// validated completely before anything changes. Restored identities are not
// live: only a new authenticated announcement makes them members again. An
// existing higher watermark is never lowered.
func (t *Table) Restore(saved map[string][2]uint64) error {
	if len(saved) > t.max {
		return fmt.Errorf("%w: %d watermarks exceed the limit %d", ErrCapacity, len(saved), t.max)
	}
	for id, w := range saved {
		if !config.ValidID(id) || len(id) > MaxIDLen || w[0] == 0 || w[1] == 0 {
			return fmt.Errorf("%w: watermark for %q", ErrInvalid, id)
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	merged := make(map[string][2]uint64, len(saved)+len(t.watermarks))
	for id, w := range t.watermarks {
		merged[id] = w
	}
	for id, w := range saved {
		if old, ok := merged[id]; !ok || newer(w[0], w[1], old) {
			merged[id] = w
		}
	}
	if len(merged) > t.max {
		return fmt.Errorf("%w: merged watermarks exceed the limit %d", ErrCapacity, t.max)
	}
	t.watermarks = merged
	return nil
}
