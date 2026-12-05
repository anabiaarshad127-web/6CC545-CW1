package app

import (
	"net/http"
	"sort"
	"time"

	"example.edu/6cc545/cw1/internal/httpapi"
	"example.edu/6cc545/cw1/internal/state"
)

// Final integration: GET /v1/diagnostics returns one detached snapshot of the
// counters that are otherwise spread over /v1/peers, /v1/files, /v1/events,
// /v1/membership and /v1/sync. It is read-only, needs the reader role in
// secure mode, and contains no tokens, keys or file content.

type diagPeer struct {
	ID          string `json:"id"`
	Status      string `json:"status,omitempty"`
	Incarnation uint64 `json:"incarnation,omitempty"`
	AgeMillis   int64  `json:"last_seen_ms_ago,omitempty"`
	Available   bool   `json:"available"`
}

func diagnosticsHandler(nodeID string, peers *state.Registry, catalog *state.Catalog, hub *eventHub, cl *cluster, started time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			httpapi.ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, diagnostics(nodeID, peers, catalog, hub, cl, started))
	}
}

func diagnostics(nodeID string, peers *state.Registry, catalog *state.Catalog, hub *eventHub, cl *cluster, started time.Time) map[string]any {
	files := catalog.Snapshot()
	var bytes int64
	for _, f := range files {
		bytes += f.Size
	}

	// Peer availability: in cluster mode a member is available while its last
	// accepted announcement is younger than the TTL; otherwise the registry
	// status (online/offline) from the last contact is reported.
	list := []diagPeer{}
	if cl != nil {
		now, ttl := cl.now(), cl.c.MemberTTL
		for _, p := range cl.table.Snapshot() {
			age := now.Sub(p.LastSeen)
			list = append(list, diagPeer{ID: p.ID, Incarnation: p.Incarnation, AgeMillis: age.Milliseconds(), Available: age < ttl})
		}
	} else {
		for _, p := range peers.Snapshot() {
			list = append(list, diagPeer{ID: p.ID, Status: p.Status, Available: p.Status == "online"})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	available := 0
	for _, p := range list {
		if p.Available {
			available++
		}
	}

	out := map[string]any{
		"node_id":        nodeID,
		"uptime_seconds": int64(time.Since(started).Seconds()),
		"peers":          map[string]any{"known": len(list), "available": available, "list": list},
		"files":          map[string]any{"stored": len(files), "bytes": bytes},
		"events": map[string]uint64{
			"published":       hub.published.Load(),
			"delivered":       hub.delivered.Load(),
			"dropped":         hub.dropped.Load(),
			"publish_failed":  hub.failed.Load(),
			"forward_sent":    hub.fwd.Sent.Load(),
			"forward_retried": hub.fwd.Retried.Load(),
			"forward_dropped": hub.fwd.Dropped.Load(),
		},
	}
	if cl != nil {
		cl.mu.Lock()
		candidates := len(cl.candidates)
		cl.mu.Unlock()
		nQuarantined := 0
		if q, ok := cl.book.status()["quarantine"].([]quarantined); ok {
			nQuarantined = len(q)
		}
		out["membership"] = map[string]any{
			"incarnation": cl.incarnation, "candidates": candidates,
			"joined": cl.stats.joined.Load(), "expired": cl.stats.expired.Load(),
			"replay_rejected": cl.stats.replays.Load(), "identity_rejected": cl.stats.identityRejected.Load(),
		}
		out["transfers"] = map[string]uint64{
			"fetched": cl.stats.fetched.Load(), "failed": cl.stats.fetchFailed.Load(),
			"sync_runs": cl.stats.syncRuns.Load(), "sync_failed": cl.stats.syncFailed.Load(),
			"equivocations": cl.stats.equivocations.Load(), "quarantined": uint64(nQuarantined),
		}
	}
	return out
}
