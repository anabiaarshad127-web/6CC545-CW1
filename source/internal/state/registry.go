package state

import (
	"errors"
	"sort"
	"sync"

	"example.edu/6cc545/cw1/internal/model"
)

var ErrDuplicate = errors.New("duplicate peer ID")
var ErrMissing = errors.New("peer not found")

type Registry struct {
	mu    sync.RWMutex
	peers map[string]model.Peer
	valid func(string) bool // Week 8 address rule; nil means the CW1 loopback rule
}

func NewRegistry() *Registry {
	return &Registry{peers: make(map[string]model.Peer)}
}

// NewRegistryWith uses the given address rule for peers (Week 8).
func NewRegistryWith(valid func(string) bool) *Registry {
	return &Registry{peers: make(map[string]model.Peer), valid: valid}
}

func (s *Registry) check(p model.Peer) error {
	if s.valid != nil {
		return p.ValidateWith(s.valid)
	}
	return p.Validate()
}

// Discovered records a peer learnt by contacting a seed (Week 8). Only the
// gRPC address is known, so the HTTP address is left empty. An existing
// entry for the same ID is updated, because a restarted peer may answer
// from the same seed again.
func (s *Registry) Discovered(id, grpcAddress string) error {
	p := model.Peer{ID: id, HTTPAddress: grpcAddress, GRPCAddress: grpcAddress, Status: "online"}
	if err := s.check(p); err != nil {
		return err
	}
	p.HTTPAddress = ""
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.peers[id]; ok && old.HTTPAddress != "" {
		old.GRPCAddress, old.Status = grpcAddress, "online"
		s.peers[id] = old
		return nil
	}
	s.peers[id] = p
	return nil
}

func (s *Registry) Add(p model.Peer) error {
	// Validate the peer before storing it.
	if err := s.check(p); err != nil {
		return err
	}

	// Keep the duplicate check and insertion inside the same lock.
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.peers[p.ID]; exists {
		return ErrDuplicate
	}

	s.peers[p.ID] = p
	return nil
}

func (s *Registry) Snapshot() []model.Peer {
	// Copy the records while the map is protected.
	s.mu.RLock()
	peers := make([]model.Peer, 0, len(s.peers))

	for _, p := range s.peers {
		peers = append(peers, p)
	}
	s.mu.RUnlock()

	// Sort the independent copy by peer ID.
	sort.Slice(peers, func(i, j int) bool {
		return peers[i].ID < peers[j].ID
	})

	return peers
}

func (s *Registry) Get(id string) (model.Peer, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	p, ok := s.peers[id]
	if !ok {
		return p, ErrMissing
	}
	return p, nil
}

// DiscoveredPeer (Week 9) registers a peer whose identity was verified over
// mutual TLS. peerAddress is the host:port of its peer HTTPS listener and is
// stored as HTTPAddress: in secure mode that is the only HTTP endpoint one
// node calls on another. Both addresses pass the node's address rule.
func (s *Registry) DiscoveredPeer(id, grpcAddress, peerAddress string) error {
	p := model.Peer{ID: id, HTTPAddress: peerAddress, GRPCAddress: grpcAddress, Status: "online"}
	if err := s.check(p); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.peers[id] = p
	return nil
}

// SetStatus marks a registered peer online or offline (Week 10 membership).
func (s *Registry) SetStatus(id, status string) {
	if status != "online" && status != "offline" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.peers[id]; ok {
		p.Status = status
		s.peers[id] = p
	}
}
