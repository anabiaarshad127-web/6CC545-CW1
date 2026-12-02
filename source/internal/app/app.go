package app

import (
	"context"
	"errors"
	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/httpapi"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

// Run is a supplied lifecycle example. Explain its ownership and cleanup decisions.
func Run(ctx context.Context, c config.Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if err := CheckStage(c); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { httpapi.ErrorJSON(w, 404, "not_found") })
	// Week 8: /healthz is local readiness. It returns 503 until storage is
	// recovered and the HTTP listener is open, and again once shutdown
	// starts. It does not depend on peers: a peer failure is expected
	// behaviour, not an unhealthy node.
	var ready atomic.Bool
	health := httpapi.Health(c.ID)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && !ready.Load() {
			httpapi.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"node_id": c.ID, "status": "not_ready"})
			return
		}
		health(w, r)
	})
	stop, err := Wire(ctx, c, mux)
	if err != nil {
		return err
	}
	defer stop()
	ln, err := net.Listen("tcp", c.HTTP)
	if err != nil {
		return fmt.Errorf("listen HTTP %s: %w", c.HTTP, err)
	}
	defer ln.Close()
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: c.Timeout, ReadTimeout: 2 * c.Timeout, WriteTimeout: 2 * c.Timeout, IdleTimeout: 30 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	ready.Store(true)
	if c.Container() {
		log.Printf("node=%s http=%s advertise=%s ready (deployment mode, closed lab, no TLS until Week 9)", c.ID, ln.Addr(), c.HTTPAdvertise)
	} else {
		log.Printf("node=%s http=%s ready (loopback teaching service; no authentication)", c.ID, ln.Addr())
	}
	select {
	case err = <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		ready.Store(false)
		// Use a fresh context: the application context is already cancelled.
		shutdownCtx, closeCtx := context.WithTimeout(context.Background(), c.Timeout)
		defer closeCtx()
		shutdownErr := srv.Shutdown(shutdownCtx)
		if shutdownErr != nil {
			_ = srv.Close()
		}
		<-done
		// Week 7: a client can hold a connection on which it never sends a
		// request (Go's transport dials spare connections under parallel
		// load). Shutdown waits for such connections, so the deadline is the
		// bound: after it, the remaining connections are closed and the stop
		// still counts as clean. Any other error is returned.
		if errors.Is(shutdownErr, context.DeadlineExceeded) {
			log.Printf("node=%s HTTP shutdown deadline (%s) reached; remaining idle connections were closed", c.ID, c.Timeout)
			return nil
		}
		if shutdownErr != nil {
			return fmt.Errorf("HTTP shutdown: %w", shutdownErr)
		}
		return nil
	}
}
