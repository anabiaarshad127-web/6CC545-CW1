package app

// Week 10: membership, authenticated gossip and reconciliation.
//
// Membership. Every node announces itself to its peers once per heartbeat
// on POST /v1/peer/announce (mutual TLS plus a reader token bound to the
// certificate). An announcement becomes membership only through
// membership.Table.Accept with the identity the TLS handshake proved, and
// only if its (incarnation, sequence) is above the durable watermark for that
// identity. Liveness is local receive time. Addresses learnt from seeds or
// from other nodes' lists are candidates: they are contacted, but nothing is
// believed about them until they announce themselves directly.
//
// Reconciliation. A small pool of workers (SyncWorkers) takes peer IDs from
// a bounded queue. Each run fetches the peer's versioned catalogue, plans
// with syncstate, and installs each winner through versionBook.remoteCommit
// (per-name lock, re-check, verified transfer, then the version record).
// Work is queued by a peer.file.added event, by a peer joining, and by a
// periodic anti-entropy tick that repairs lost events. Unavailable peers are
// backed off exponentially (1 s doubling to 30 s).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/httpapi"
	"example.edu/6cc545/cw1/internal/membership"
	"example.edu/6cc545/cw1/internal/state"
	"example.edu/6cc545/cw1/internal/storage"
	"example.edu/6cc545/cw1/internal/syncstate"
	"example.edu/6cc545/cw1/internal/transfer"
)

// Event kinds added in Week 10.
const (
	KindFileSynced  = "file.synced"  // a remote winner was verified and committed here
	KindPeerJoined  = "peer.joined"  // a peer's direct announcement made it live
	KindPeerExpired = "peer.expired" // no acceptable announcement within the TTL
)

// Gossip bounds.
const (
	maxGossipBody   = 64 << 10
	maxCandidates   = 32
	maxCatalogBytes = 2 << 20
	maxBackoff      = 30 * time.Second
)

type candidate struct {
	ID      string `json:"id"`
	Address string `json:"address"`
}

// gossip is the body of POST /v1/peer/announce.
type gossip struct {
	Announcement  membership.Announcement `json:"announcement"`
	GRPCAdvertise string                  `json:"grpc_advertise"`
	Candidates    []candidate             `json:"candidates"`
}

type gossipReply struct {
	Accepted   bool        `json:"accepted"`
	Candidates []candidate `json:"candidates"`
}

type catalogReply struct {
	NodeID string                `json:"node_id"`
	Files  []syncstate.Versioned `json:"files"`
}

type clusterStats struct {
	announceSent, announceFailed                 atomic.Uint64
	accepted, replays, identityRejected, invalid atomic.Uint64
	syncRuns, syncFailed, fetched, fetchFailed   atomic.Uint64
	notWinner, equivocations, expired, joined    atomic.Uint64
}

type cluster struct {
	c     config.Config
	kit   *secureKit
	files *fileService
	book  *versionBook
	hub   *eventHub
	peers *state.Registry
	log   *slog.Logger
	now   func() time.Time

	table       *membership.Table
	incarnation uint64
	seq         atomic.Uint64
	wmPath      string
	wmMu        sync.Mutex

	mu         sync.Mutex
	candidates map[string]string // id -> peer URL, not yet authenticated
	seedIDs    map[string]string // seed URL -> verified identity
	grpcOf     map[string]string // id -> gRPC address from its own announcement
	failures   map[string]int
	notBefore  map[string]time.Time
	pending    map[string]bool

	queue chan string
	stats clusterStats
}

func newCluster(c config.Config, kit *secureKit, files *fileService, hub *eventHub, peers *state.Registry, log *slog.Logger) (*cluster, error) {
	if c.Heartbeat == 0 {
		c.Heartbeat, c.MemberTTL, c.SyncInterval, c.SyncWorkers = config.DefaultHeartbeat, config.DefaultMemberTTL, config.DefaultSyncInterval, config.DefaultSyncWorkers
	}
	// The table holds at most the enrolled roster (bounded to 128).
	max := len(kit.allow)
	if max < 1 {
		max = 1
	}
	if max > 128 {
		max = 128
	}
	table, err := membership.New(max, c.MemberTTL)
	if err != nil {
		return nil, err
	}
	// Restore replay watermarks before any network traffic.
	wmPath := filepath.Join(stateDir(c.Data), "watermarks.json")
	var saved map[string][2]uint64
	switch err := readJSON(wmPath, &saved); {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := table.Restore(saved); err != nil {
			return nil, fmt.Errorf("restore watermarks: %w", err)
		}
	}
	// Advance and persist our own incarnation before the first announcement.
	inc, err := advanceIncarnation(c.Data, c.ID)
	if err != nil {
		return nil, err
	}
	list, err := files.store.Snapshot()
	if err != nil {
		return nil, err
	}
	book, err := loadVersionBook(c.Data, c.ID, list)
	if err != nil {
		return nil, err
	}
	files.book = book
	return &cluster{c: c, kit: kit, files: files, book: book, hub: hub, peers: peers, log: log, now: time.Now,
		table: table, incarnation: inc, wmPath: wmPath,
		candidates: map[string]string{}, seedIDs: map[string]string{}, grpcOf: map[string]string{},
		failures: map[string]int{}, notBefore: map[string]time.Time{}, pending: map[string]bool{},
		queue: make(chan string, 128)}, nil
}

// start runs the announcer, the expiry tick, the anti-entropy tick and the
// reconciliation workers until ctx ends.
func (cl *cluster) start(ctx context.Context, wg *sync.WaitGroup) {
	cl.log.Info("membership started", "incarnation", cl.incarnation, "heartbeat", cl.c.Heartbeat.String(),
		"ttl", cl.c.MemberTTL.String(), "sync_interval", cl.c.SyncInterval.String(), "workers", cl.c.SyncWorkers)
	wg.Add(1)
	go func() {
		defer wg.Done()
		t := time.NewTicker(cl.c.Heartbeat)
		defer t.Stop()
		for {
			cl.announceRound(ctx)
			cl.expireRound()
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		t := time.NewTicker(cl.c.SyncInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				for _, p := range cl.table.Snapshot() {
					cl.enqueue(p.ID)
				}
			}
		}
	}()
	for i := 0; i < cl.c.SyncWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case id := <-cl.queue:
					cl.mu.Lock()
					delete(cl.pending, id)
					cl.mu.Unlock()
					cl.syncPeer(ctx, id)
				}
			}
		}()
	}
}

// enqueue asks for a reconciliation with id; duplicates and overflow are
// dropped (the periodic tick repairs anything lost).
func (cl *cluster) enqueue(id string) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if cl.pending[id] {
		return
	}
	select {
	case cl.queue <- id:
		cl.pending[id] = true
	default:
	}
}

// ---- membership -----------------------------------------------------------

func (cl *cluster) announcement() membership.Announcement {
	return membership.Announcement{ID: cl.c.ID, Address: cl.c.PeerHTTPAdvertise, Incarnation: cl.incarnation, Sequence: cl.seq.Add(1)}
}

// addCandidate records an unauthenticated address for an enrolled identity.
func (cl *cluster) addCandidate(id, addr string) {
	if !cl.kit.allowed(id) || !membership.ValidAddress(addr) {
		return
	}
	if _, live := cl.table.Get(id); live {
		return
	}
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if _, ok := cl.candidates[id]; !ok && len(cl.candidates) >= maxCandidates {
		return
	}
	cl.candidates[id] = addr
}

// targets: live members, candidates, and seeds whose identity is known.
func (cl *cluster) targets(ctx context.Context) map[string]string {
	out := map[string]string{}
	for _, p := range cl.table.Snapshot() {
		out[p.ID] = p.Address
	}
	cl.mu.Lock()
	for id, a := range cl.candidates {
		if _, ok := out[id]; !ok {
			out[id] = a
		}
	}
	var unknown []string
	for _, s := range cl.c.PeerSeeds {
		if _, ok := cl.seedIDs[s]; !ok {
			unknown = append(unknown, s)
		}
	}
	cl.mu.Unlock()
	// A seed is only a first contact: hello proves which identity answers
	// there, and from then on it is an ordinary candidate.
	for _, s := range unknown {
		hctx, cancel := context.WithTimeout(ctx, cl.c.Timeout)
		h, err := cl.kit.helloPeer(hctx, s)
		cancel()
		if err != nil {
			cl.log.Debug("seed not reachable yet", "seed", s, "error", err.Error())
			continue
		}
		cl.mu.Lock()
		cl.seedIDs[s] = h.NodeID
		cl.mu.Unlock()
		cl.log.Info("seed identified over mutual TLS", "seed", s, "peer", h.NodeID)
		if _, ok := out[h.NodeID]; !ok && cl.kit.allowed(h.NodeID) {
			out[h.NodeID] = strings.TrimRight(s, "/")
			cl.addCandidate(h.NodeID, out[h.NodeID])
		}
	}
	return out
}

// announceRound sends one announcement to every target concurrently, each
// bounded by the node timeout.
func (cl *cluster) announceRound(ctx context.Context) {
	var wg sync.WaitGroup
	for id, addr := range cl.targets(ctx) {
		if id == cl.c.ID {
			continue
		}
		wg.Add(1)
		go func(id, addr string) {
			defer wg.Done()
			if err := cl.announceTo(ctx, id, addr); err != nil {
				cl.stats.announceFailed.Add(1)
				cl.log.Debug("announce failed", "peer", id, "error", err.Error())
				return
			}
			cl.stats.announceSent.Add(1)
		}(id, addr)
	}
	wg.Wait()
}

func (cl *cluster) announceTo(ctx context.Context, id, addr string) error {
	body, err := json.Marshal(gossip{Announcement: cl.announcement(), GRPCAdvertise: cl.c.GRPCAdvertise, Candidates: cl.liveCandidates(id)})
	if err != nil {
		return err
	}
	rctx, cancel := context.WithTimeout(ctx, cl.c.Timeout)
	defer cancel()
	resp, err := cl.kit.peerRequest(rctx, id, http.MethodPost, addr+"/v1/peer/announce", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	var reply gossipReply
	dec := json.NewDecoder(io.LimitReader(resp.Body, maxGossipBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&reply); err != nil {
		return fmt.Errorf("decode reply: %w", err)
	}
	if len(reply.Candidates) > maxCandidates {
		return errors.New("too many candidates in reply")
	}
	for _, c := range reply.Candidates {
		if c.ID != cl.c.ID {
			cl.addCandidate(c.ID, c.Address)
		}
	}
	return nil
}

// liveCandidates lists live members (except the receiver) for gossip.
func (cl *cluster) liveCandidates(except string) []candidate {
	out := []candidate{}
	for _, p := range cl.table.Snapshot() {
		if p.ID != except && len(out) < maxCandidates {
			out = append(out, candidate{ID: p.ID, Address: p.Address})
		}
	}
	return out
}

// handleAnnounce serves POST /v1/peer/announce (behind peerAuth).
func (cl *cluster) handleAnnounce(w http.ResponseWriter, r *http.Request) {
	id := peerFrom(r.Context())
	var g gossip
	if err := decodeBounded(w, r, &g, maxGossipBody); err != nil {
		cl.stats.invalid.Add(1)
		httpapi.ErrorJSON(w, http.StatusBadRequest, "invalid_announcement")
		return
	}
	if len(g.Candidates) > maxCandidates || (g.GRPCAdvertise != "" && !config.ValidAdvertisedAddress(g.GRPCAdvertise)) {
		cl.stats.invalid.Add(1)
		httpapi.ErrorJSON(w, http.StatusBadRequest, "invalid_announcement")
		return
	}
	_, wasLive := cl.table.Get(id)
	err := cl.table.Accept(g.Announcement, id, cl.now())
	switch {
	case errors.Is(err, membership.ErrIdentity):
		cl.stats.identityRejected.Add(1)
		httpapi.ErrorJSON(w, http.StatusForbidden, "identity_mismatch")
		return
	case errors.Is(err, membership.ErrReplay):
		cl.stats.replays.Add(1)
		httpapi.ErrorJSON(w, http.StatusConflict, "stale_announcement")
		return
	case errors.Is(err, membership.ErrCapacity):
		httpapi.ErrorJSON(w, http.StatusForbidden, "membership_full")
		return
	case err != nil:
		cl.stats.invalid.Add(1)
		httpapi.ErrorJSON(w, http.StatusBadRequest, "invalid_announcement")
		return
	}
	cl.stats.accepted.Add(1)
	if err := cl.saveWatermarks(); err != nil {
		cl.log.Error("persist watermarks failed", "error", err.Error())
		httpapi.ErrorJSON(w, http.StatusInternalServerError, "state_error")
		return
	}
	cl.mu.Lock()
	delete(cl.candidates, id)
	cl.grpcOf[id] = g.GRPCAdvertise
	cl.mu.Unlock()
	if !wasLive {
		cl.joined(id, g)
	}
	for _, c := range g.Candidates {
		if c.ID != cl.c.ID {
			cl.addCandidate(c.ID, c.Address)
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, gossipReply{Accepted: true, Candidates: cl.liveCandidates(id)})
}

func (cl *cluster) joined(id string, g gossip) {
	cl.stats.joined.Add(1)
	if u, err := url.Parse(g.Announcement.Address); err == nil && g.GRPCAdvertise != "" {
		if err := cl.peers.DiscoveredPeer(id, g.GRPCAdvertise, u.Host); err != nil {
			cl.log.Warn("peer not added to the registry", "peer", id, "error", err.Error())
		}
	}
	cl.log.Info("peer joined (direct authenticated announcement)", "peer", id, "incarnation", g.Announcement.Incarnation, "sequence", g.Announcement.Sequence)
	cl.hub.publish(KindPeerJoined, id)
	cl.enqueue(id)
}

func (cl *cluster) saveWatermarks() error {
	cl.wmMu.Lock()
	defer cl.wmMu.Unlock()
	return writeJSONAtomic(cl.wmPath, cl.table.Watermarks())
}

func (cl *cluster) expireRound() {
	for _, id := range cl.table.Expire(cl.now()) {
		cl.stats.expired.Add(1)
		cl.peers.SetStatus(id, "offline")
		// Keep trying the last address: a restarted peer announces with a
		// new incarnation and becomes live again.
		if p, ok := cl.lastAddress(id); ok {
			cl.addCandidate(id, p)
		}
		cl.log.Info("peer expired (no accepted announcement within the TTL)", "peer", id)
		cl.hub.publish(KindPeerExpired, id)
	}
}

func (cl *cluster) lastAddress(id string) (string, bool) {
	p, err := cl.peers.Get(id)
	if err != nil || p.HTTPAddress == "" {
		return "", false
	}
	return "https://" + p.HTTPAddress, true
}

// ---- reconciliation ------------------------------------------------------

func (cl *cluster) backedOff(id string) bool {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	return cl.now().Before(cl.notBefore[id])
}

func (cl *cluster) result(id string, err error) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if err == nil {
		delete(cl.failures, id)
		delete(cl.notBefore, id)
		return
	}
	n := cl.failures[id] + 1
	cl.failures[id] = n
	d := time.Second << min(n-1, 5)
	if d > maxBackoff {
		d = maxBackoff
	}
	cl.notBefore[id] = cl.now().Add(d)
}

// syncPeer reconciles with one live member.
func (cl *cluster) syncPeer(ctx context.Context, id string) {
	p, live := cl.table.Get(id)
	if !live || cl.backedOff(id) {
		return
	}
	cl.stats.syncRuns.Add(1)
	remote, err := cl.fetchCatalog(ctx, p)
	if err != nil {
		cl.stats.syncFailed.Add(1)
		cl.result(id, err)
		if ctx.Err() == nil {
			cl.log.Info("reconciliation failed", "peer", id, "error", err.Error())
		}
		return
	}
	plan, conflicts, err := syncstate.PlanWithConflicts(cl.book.snapshot(), remote)
	if err != nil {
		cl.stats.syncFailed.Add(1)
		cl.result(id, err)
		cl.log.Warn("peer catalogue rejected", "peer", id, "error", err.Error())
		return
	}
	for _, c := range conflicts {
		cl.stats.equivocations.Add(1)
		cl.book.recordConflict(id, c)
		cl.log.Warn("equivocation quarantined", "peer", id, "name", c.Remote.Name, "version", c.Remote.Version, "writer", c.Remote.WriterID)
	}
	var failed error
	for _, v := range plan {
		if ctx.Err() != nil {
			return
		}
		if err := cl.install(ctx, p, v); err != nil {
			failed = err
		}
	}
	cl.result(id, failed)
}

func (cl *cluster) fetchCatalog(ctx context.Context, p membership.Peer) ([]syncstate.Versioned, error) {
	rctx, cancel := context.WithTimeout(ctx, cl.c.Timeout)
	defer cancel()
	resp, err := cl.kit.peerRequest(rctx, p.ID, http.MethodGet, p.Address+"/v1/peer/catalog", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("catalogue status %d", resp.StatusCode)
	}
	var reply catalogReply
	dec := json.NewDecoder(io.LimitReader(resp.Body, maxCatalogBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&reply); err != nil {
		return nil, fmt.Errorf("decode catalogue: %w", err)
	}
	if reply.NodeID != p.ID {
		return nil, fmt.Errorf("catalogue node_id %q from %q", reply.NodeID, p.ID)
	}
	return reply.Files, nil
}

// install transfers one winner from the member that offered it.
func (cl *cluster) install(ctx context.Context, p membership.Peer, v syncstate.Versioned) error {
	u, err := url.Parse(p.Address)
	if err != nil {
		return err
	}
	client := cl.kit.transferClient(p.ID)
	err = cl.book.remoteCommit(ctx, p.ID, v, func(ctx context.Context) (storage.Metadata, error) {
		return transfer.Fetch(ctx, client, cl.files.store, transfer.Request{
			URL: p.Address + "/v1/peer/files/" + url.PathEscape(v.Name), AllowedHost: u.Host,
			Name: v.Name, Size: v.Size, SHA256: v.SHA256,
		})
	})
	switch {
	case errors.Is(err, errNotWinner):
		cl.stats.notWinner.Add(1)
		return nil
	case errors.Is(err, syncstate.ErrEquivocation):
		cl.stats.equivocations.Add(1)
		return nil
	case err != nil:
		cl.stats.fetchFailed.Add(1)
		if ctx.Err() == nil {
			cl.log.Warn("transfer failed; previous file kept", "peer", p.ID, "name", v.Name, "error", err.Error())
		}
		return err
	}
	cl.stats.fetched.Add(1)
	if err := cl.files.refreshCatalog(); err != nil {
		cl.log.Error("catalogue refresh failed", "error", err.Error())
	}
	cl.log.Info("file synchronised", "peer", p.ID, "name", v.Name, "version", v.Version, "writer", v.WriterID, "sha256", v.SHA256)
	cl.hub.publish(KindFileSynced, v.Name)
	return nil
}

// handleCatalog serves GET /v1/peer/catalog (behind peerAuth).
func (cl *cluster) handleCatalog(w http.ResponseWriter, r *http.Request) {
	httpapi.WriteJSON(w, http.StatusOK, catalogReply{NodeID: cl.c.ID, Files: cl.book.snapshot()})
}

// ---- client API views -------------------------------------------------------

type memberView struct {
	ID          string `json:"id"`
	Address     string `json:"address"`
	Incarnation uint64 `json:"incarnation"`
	Sequence    uint64 `json:"sequence"`
	AgeMillis   int64  `json:"last_seen_ms_ago"`
}

func (cl *cluster) membershipView() map[string]any {
	now := cl.now()
	members := []memberView{}
	for _, p := range cl.table.Snapshot() {
		members = append(members, memberView{ID: p.ID, Address: p.Address, Incarnation: p.Incarnation, Sequence: p.Sequence, AgeMillis: now.Sub(p.LastSeen).Milliseconds()})
	}
	cl.mu.Lock()
	cands := []candidate{}
	for id, a := range cl.candidates {
		cands = append(cands, candidate{ID: id, Address: a})
	}
	cl.mu.Unlock()
	sort.Slice(cands, func(i, j int) bool { return cands[i].ID < cands[j].ID })
	wm := map[string][2]uint64{}
	for id, w := range cl.table.Watermarks() {
		wm[id] = w
	}
	return map[string]any{
		"node_id": cl.c.ID, "incarnation": cl.incarnation, "sequence": cl.seq.Load(),
		"heartbeat": cl.c.Heartbeat.String(), "ttl": cl.c.MemberTTL.String(),
		"members": members, "candidates": cands, "watermarks": wm,
		"stats": map[string]uint64{
			"announce_sent": cl.stats.announceSent.Load(), "announce_failed": cl.stats.announceFailed.Load(),
			"accepted": cl.stats.accepted.Load(), "replay_rejected": cl.stats.replays.Load(),
			"identity_rejected": cl.stats.identityRejected.Load(), "invalid": cl.stats.invalid.Load(),
			"joined": cl.stats.joined.Load(), "expired": cl.stats.expired.Load(),
		},
	}
}

func (cl *cluster) syncView() map[string]any {
	v := cl.book.status()
	v["stats"] = map[string]uint64{
		"sync_runs": cl.stats.syncRuns.Load(), "sync_failed": cl.stats.syncFailed.Load(),
		"fetched": cl.stats.fetched.Load(), "fetch_failed": cl.stats.fetchFailed.Load(),
		"not_winner": cl.stats.notWinner.Load(), "equivocations": cl.stats.equivocations.Load(),
	}
	return v
}

func (cl *cluster) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/membership", func(w http.ResponseWriter, r *http.Request) { httpapi.WriteJSON(w, http.StatusOK, cl.membershipView()) })
	mux.HandleFunc("GET /v1/sync", func(w http.ResponseWriter, r *http.Request) { httpapi.WriteJSON(w, http.StatusOK, cl.syncView()) })
}

// decodeBounded reads exactly one JSON object of at most limit bytes.
func decodeBounded(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		return errors.New("content type")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data")
	}
	return nil
}
