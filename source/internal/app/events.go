package app

// Week 6: one event bus per node, created once in Wire and shared by every
// publisher (HTTP handlers, storage, peer adapters) and every consumer.
//
// Consumers:
//   - audit: writes one structured log line per event (metadata only)
//   - counter: counts events per kind and keeps the last 100 for /v1/events
//
// Peer notification: a Forward worker offers each local file.added event to
// the configured peers. An inbound notification is published locally under a
// different kind (peer.file.added), which is never forwarded, so a received
// event cannot be rebroadcast in a loop.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"example.edu/6cc545/cw1/internal/events"
	"example.edu/6cc545/cw1/internal/httpapi"
	"example.edu/6cc545/cw1/internal/ipc"
	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/state"
)

// Event kinds used by the node.
const (
	KindFileAdded     = "file.added"      // a local commit succeeded (Week 6: metadata registered)
	KindPeerFileAdded = "peer.file.added" // a peer reported its own file.added (never forwarded)
)

// AllKinds lists the kinds the consumers subscribe to.
var AllKinds = []string{KindFileAdded, KindPeerFileAdded, KindPeerDiscovered, KindFileSynced, KindPeerJoined, KindPeerExpired}

const recentEvents = 100

type eventHub struct {
	nodeID string
	bus    *events.Bus
	log    *slog.Logger
	idBase string
	seq    atomic.Uint64

	published                  atomic.Uint64 // events accepted by the bus (local and inbound)
	delivered, dropped, failed atomic.Uint64 // publication outcomes
	fwd                        events.ForwardStats

	mu     sync.Mutex
	counts map[string]uint64
	recent []events.Event
	seen   *dedupe
}

func newEventHub(nodeID string, capacity int, log *slog.Logger) (*eventHub, error) {
	if capacity == 0 {
		capacity = 64
	}
	bus, err := events.New(capacity)
	if err != nil {
		return nil, err
	}
	return &eventHub{
		nodeID: nodeID, bus: bus, log: log,
		// IDs stay unique across restarts: start time plus a counter.
		idBase: strconv.FormatInt(time.Now().UnixNano(), 36),
		counts: map[string]uint64{}, seen: newDedupe(256),
	}, nil
}

// publish creates a local event and records the delivery outcome. A failed
// or partial delivery never undoes the operation that produced the event.
func (h *eventHub) publish(kind, name string) events.Event {
	e, _ := h.publishWith(kind, name)
	return e
}

// publishWith also returns the delivery counts, so a caller can report them.
func (h *eventHub) publishWith(kind, name string) (events.Event, events.Delivery) {
	e := events.Event{ID: fmt.Sprintf("%s-%s-%d", h.nodeID, h.idBase, h.seq.Add(1)), Kind: kind, Origin: h.nodeID, Name: name}
	return e, h.offer(e)
}

func (h *eventHub) offer(e events.Event) events.Delivery {
	d, err := h.bus.Publish(e)
	if err != nil {
		h.failed.Add(1)
		h.log.Warn("event not published", "id", e.ID, "kind", e.Kind, "error", err.Error())
		return d
	}
	h.published.Add(1)
	h.delivered.Add(uint64(d.Delivered))
	h.dropped.Add(uint64(d.Dropped))
	if d.Dropped > 0 {
		h.log.Warn("event dropped for slow subscriber", "id", e.ID, "kind", e.Kind, "delivered", d.Delivered, "dropped", d.Dropped)
	}
	return d
}

// inbound handles a notification from a peer: validate, ignore our own
// events, drop duplicates within a bounded window, then publish it under the
// non-forwarded kind. It reports whether the event was new.
func (h *eventHub) inbound(e events.Event) bool {
	if e.Validate() != nil || e.Kind != KindFileAdded || e.Origin == h.nodeID {
		return false
	}
	if !h.seen.add(e.Origin + "/" + e.ID) {
		return false
	}
	e.Kind = KindPeerFileAdded
	h.offer(e)
	return true
}

// start subscribes the two consumers. They run until the bus is closed.
func (h *eventHub) start(wg *sync.WaitGroup) error {
	for _, kind := range AllKinds {
		audit, err := h.bus.Subscribe(kind)
		if err != nil {
			return err
		}
		counter, err := h.bus.Subscribe(kind)
		if err != nil {
			audit.Cancel()
			return err
		}
		wg.Add(2)
		go func() {
			defer wg.Done()
			for e := range audit.C {
				h.log.Info("event", "id", e.ID, "kind", e.Kind, "origin", e.Origin, "name", e.Name)
			}
		}()
		go func() {
			defer wg.Done()
			for e := range counter.C {
				h.mu.Lock()
				h.counts[e.Kind]++
				h.recent = append(h.recent, e)
				if len(h.recent) > recentEvents {
					h.recent = append([]events.Event(nil), h.recent[len(h.recent)-recentEvents:]...)
				}
				h.mu.Unlock()
			}
		}()
	}
	return nil
}

func (h *eventHub) close() { _ = h.bus.Close() }

// snapshot returns a detached view for /v1/events and diagnostics.
func (h *eventHub) snapshot(kind string) map[string]any {
	h.mu.Lock()
	recent := make([]events.Event, 0, len(h.recent))
	for _, e := range h.recent {
		if kind == "" || e.Kind == kind {
			recent = append(recent, e)
		}
	}
	counts := make(map[string]uint64, len(h.counts))
	for k, v := range h.counts {
		counts[k] = v
	}
	h.mu.Unlock()
	return map[string]any{
		"events": recent,
		"stats": map[string]any{
			"consumed_by_counter": counts,
			"published":           h.published.Load(),
			"queue_delivered":     h.delivered.Load(),
			"queue_dropped":       h.dropped.Load(),
			"publish_failed":      h.failed.Load(),
			"subscribers":         h.bus.Subscribers(),
			"forward_sent":        h.fwd.Sent.Load(),
			"forward_retried":     h.fwd.Retried.Load(),
			"forward_dropped":     h.fwd.Dropped.Load(),
		},
	}
}

func (h *eventHub) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			httpapi.ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		kind := r.URL.Query().Get("kind")
		if kind != "" && !events.ValidTopic(kind) {
			httpapi.ErrorJSON(w, http.StatusBadRequest, "invalid_kind")
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, h.snapshot(kind))
	}
}

// forward runs one Forward worker that offers local file.added events to
// every target. send must return nil only if every target accepted the
// event; a retry may then repeat delivery to some targets, which the
// receivers' dedupe window absorbs.
func (h *eventHub) forward(ctx context.Context, wg *sync.WaitGroup, send func(context.Context, events.Event) error) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		err := h.bus.ForwardWith(ctx, KindFileAdded, send, events.DefaultForwardPolicy, &h.fwd)
		if err != nil && ctx.Err() == nil {
			h.log.Warn("forward worker stopped", "error", err.Error())
		}
	}()
}

// dedupe remembers the last n keys (bounded memory).
type dedupe struct {
	mu   sync.Mutex
	keys map[string]struct{}
	ring []string
	next int
}

func newDedupe(n int) *dedupe { return &dedupe{keys: map[string]struct{}{}, ring: make([]string, n)} }

func (d *dedupe) add(k string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.keys[k]; ok {
		return false
	}
	if old := d.ring[d.next]; old != "" {
		delete(d.keys, old)
	}
	d.ring[d.next] = k
	d.next = (d.next + 1) % len(d.ring)
	d.keys[k] = struct{}{}
	return true
}

// Notification encoding for the CW1 TCP transport (Week 6, closed local lab).
const notifyPrefix = "cw2-event "

func encodeNotice(e events.Event) (string, error) {
	b, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	return notifyPrefix + string(b), nil
}

func decodeNotice(text string) (events.Event, bool) {
	if len(text) <= len(notifyPrefix) || text[:len(notifyPrefix)] != notifyPrefix {
		return events.Event{}, false
	}
	var e events.Event
	if json.Unmarshal([]byte(text[len(notifyPrefix):]), &e) != nil {
		return events.Event{}, false
	}
	return e, true
}

// filesWithRegistration keeps the CW1 GET listing and adds the Week 6
// metadata registration: POST /v1/files with one FileMetadata record.
// file.added is published only after the catalogue accepted the record.
// Until Week 7 this is a metadata event: no file content is stored.
func filesWithRegistration(catalog *state.Catalog, hub *eventHub) http.HandlerFunc {
	list := httpapi.Files(catalog)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			list(w, r)
			return
		}
		var f model.FileMetadata
		if err := httpapi.DecodeOne(w, r, &f); err != nil {
			httpapi.RejectInput(w, err)
			return
		}
		created, err := catalog.Upsert(f)
		if err != nil {
			httpapi.ErrorJSON(w, http.StatusBadRequest, "invalid_file_metadata")
			return
		}
		e := hub.publish(KindFileAdded, f.Name)
		code := http.StatusOK
		if created {
			code = http.StatusCreated
		}
		httpapi.WriteJSON(w, code, map[string]any{"file": f, "event_id": e.ID})
	}
}

// notifyOverTCP adapts the CW1 TCP client as the Forward transport (closed
// local lab only; Week 9 moves peer traffic to mutual TLS). It returns an
// error if any target did not acknowledge, so Forward retries; receivers
// drop duplicates by (origin, ID).
func notifyOverTCP(nodeID string, targets []string, timeout time.Duration) func(context.Context, events.Event) error {
	var n atomic.Uint64
	return func(ctx context.Context, e events.Event) error {
		text, err := encodeNotice(e)
		if err != nil {
			return err
		}
		m := ipc.Message{Version: ipc.Version, RequestID: fmt.Sprintf("ev%d", n.Add(1)), NodeID: nodeID, Text: text}
		var errs []error
		for _, t := range targets {
			ack, err := ipc.SendTCP(ctx, t, m, timeout)
			if err == nil && !ack.Accepted {
				err = fmt.Errorf("%s did not accept the notification", t)
			}
			if err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
}
