package app

import (
	"context"
	"log/slog"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/rpcfiles"
	"example.edu/6cc545/cw1/internal/state"
)

// KindPeerDiscovered: a seed answered and was registered (Name is the peer ID).
const KindPeerDiscovered = "peer.discovered"

// Seed retry policy (Week 8). Peers may start in any order, so a seed that
// is not up yet is retried every SeedRetry, at most SeedAttempts times, each
// call with the node's network timeout. There is no circular startup
// dependency: the node is ready whether or not its seeds are.
const (
	SeedAttempts = 60
	SeedRetry    = time.Second
)

// discoverSeed asks a gRPC seed for its catalogue to learn its node ID. In
// Weeks 8 the reported ID is a claim over plaintext in the closed lab; Week 9
// binds identities to certificates.
func discoverSeed(ctx context.Context, c config.Config, seed string, peers *state.Registry, hub *eventHub, log *slog.Logger) {
	var lastErr error
	for attempt := 1; attempt <= SeedAttempts; attempt++ {
		resp, err := rpcfiles.Fetch(ctx, seed, c.ID, c.Timeout)
		if err == nil {
			id := resp.GetNodeId()
			switch {
			case id == c.ID:
				log.Warn("seed is this node; ignored", "seed", seed)
			case !config.ValidID(id):
				log.Warn("seed reported an invalid node ID", "seed", seed)
			default:
				if err := peers.Discovered(id, seed); err != nil {
					log.Warn("seed not registered", "seed", seed, "error", err.Error())
					return
				}
				log.Info("seed registered", "seed", seed, "peer", id, "attempt", attempt)
				hub.publish(KindPeerDiscovered, id)
			}
			return
		}
		if ctx.Err() != nil {
			return
		}
		if lastErr == nil || attempt%10 == 0 {
			log.Info("seed not reachable yet; will retry", "seed", seed, "attempt", attempt, "error", err.Error())
		}
		lastErr = err
		t := time.NewTimer(SeedRetry)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
	log.Warn("seed gave up after the retry limit", "seed", seed, "attempts", SeedAttempts, "error", lastErr.Error())
}
