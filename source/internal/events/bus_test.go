package events

// Week 6 tests added to the supplied contract tests. They run in the
// ordinary suite and under -race.

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func ev(id string) Event {
	return Event{ID: id, Kind: "file.added", Origin: "node-a", Name: id + ".txt"}
}

// Two subscribers each receive every event (fan-out); two goroutines reading
// one subscription share the events between them (work sharing).
func TestWeek06_FanOutIsNotWorkSharing(t *testing.T) {
	b, _ := New(16)
	defer b.Close()
	s1, _ := b.Subscribe("file.added")
	s2, _ := b.Subscribe("file.added")
	for i := 0; i < 10; i++ {
		if d, err := b.Publish(ev(string(rune('a' + i)))); err != nil || d.Delivered != 2 {
			t.Fatalf("publish %d: %+v %v", i, d, err)
		}
	}
	if len(s1.C) != 10 || len(s2.C) != 10 {
		t.Fatalf("fan-out: %d and %d queued, want 10 each", len(s1.C), len(s2.C))
	}
	// Work sharing: two readers on s1 together see 10 events, not 20.
	var got atomic.Int32
	var wg sync.WaitGroup
	s1.Cancel()
	for r := 0; r < 2; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range s1.C {
				got.Add(1)
			}
		}()
	}
	wg.Wait()
	if got.Load() != 10 {
		t.Fatalf("two readers of one channel got %d events, want 10 in total", got.Load())
	}
}

// Cancel does not discard events that were already queued: they can be
// drained, then the channel reports closed.
func TestWeek06_DrainAfterCancel(t *testing.T) {
	b, _ := New(4)
	defer b.Close()
	s, _ := b.Subscribe("file.added")
	b.Publish(ev("one"))
	b.Publish(ev("two"))
	s.Cancel()
	var n int
	for range s.C {
		n++
	}
	if n != 2 {
		t.Fatalf("drained %d events after cancel, want 2", n)
	}
	if d, _ := b.Publish(ev("three")); d != (Delivery{}) {
		t.Fatalf("cancelled subscriber still counted: %+v", d)
	}
}

// Publishing while subscribers join and leave, then closing, must not panic
// or race. Repeated 50 times to vary the interleaving.
func TestWeek06_PublishWhileSubscribersJoinAndLeave(t *testing.T) {
	for round := 0; round < 50; round++ {
		b, _ := New(2)
		var wg sync.WaitGroup
		stop := make(chan struct{})
		for p := 0; p < 4; p++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
						if _, err := b.Publish(ev("x")); errors.Is(err, ErrClosed) {
							return
						}
					}
				}
			}()
		}
		for j := 0; j < 4; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for k := 0; k < 20; k++ {
					s, err := b.Subscribe("file.added")
					if err != nil {
						return
					}
					select {
					case <-s.C:
					default:
					}
					s.Cancel()
				}
			}()
		}
		time.Sleep(time.Millisecond)
		b.Close()
		close(stop)
		wg.Wait()
	}
}

// A peer that always fails: Forward retries a bounded number of times, then
// drops the event, counts it and carries on with the next event.
func TestWeek06_ForwardFailedPeerIsRetriedThenDropped(t *testing.T) {
	b, _ := New(8)
	defer b.Close()
	var calls atomic.Int32
	var stats ForwardStats
	p := ForwardPolicy{SendTimeout: 50 * time.Millisecond, Attempts: 3, Backoff: 5 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ready := make(chan struct{})
	go func() {
		close(ready)
		done <- b.ForwardWith(ctx, "file.added", func(ctx context.Context, e Event) error {
			calls.Add(1)
			<-ctx.Done() // peer never answers: the per-send deadline ends the attempt
			return ctx.Err()
		}, p, &stats)
	}()
	<-ready
	deadline := time.Now().Add(2 * time.Second)
	for b.Subscribers() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	b.Publish(ev("lost-1"))
	b.Publish(ev("lost-2"))
	for stats.Dropped.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if stats.Dropped.Load() != 2 || calls.Load() != 6 || stats.Retried.Load() != 4 || stats.Sent.Load() != 0 {
		t.Fatalf("dropped=%d calls=%d retried=%d sent=%d", stats.Dropped.Load(), calls.Load(), stats.Retried.Load(), stats.Sent.Load())
	}
	if el := time.Since(start); el > time.Second {
		t.Fatalf("two failing events took %s; the retry policy is not bounded", el)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("forward returned %v", err)
	}
}

// A transient failure succeeds on retry; closing the bus ends the worker.
func TestWeek06_ForwardRetrySucceedsAndStopsOnClose(t *testing.T) {
	b, _ := New(8)
	var calls atomic.Int32
	var stats ForwardStats
	p := ForwardPolicy{SendTimeout: time.Second, Attempts: 3, Backoff: time.Millisecond}
	done := make(chan error, 1)
	go func() {
		done <- b.ForwardWith(context.Background(), "file.added", func(ctx context.Context, e Event) error {
			if calls.Add(1) == 1 {
				return errors.New("connection refused")
			}
			return nil
		}, p, &stats)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for b.Subscribers() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	b.Publish(ev("retry"))
	for stats.Sent.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if stats.Sent.Load() != 1 || stats.Retried.Load() != 1 || stats.Dropped.Load() != 0 {
		t.Fatalf("sent=%d retried=%d dropped=%d", stats.Sent.Load(), stats.Retried.Load(), stats.Dropped.Load())
	}
	b.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("forward after close: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("forward did not stop when the bus closed")
	}
}

func TestWeek06_EventValidation(t *testing.T) {
	long := string(make([]byte, MaxFieldLen+1))
	for _, e := range []Event{{ID: "1", Kind: "has space", Origin: "a", Name: "n"}, {ID: long, Kind: "k", Origin: "a", Name: "n"}, {ID: "1", Kind: "k", Origin: "", Name: "n"}} {
		if e.Validate() == nil {
			t.Errorf("accepted %+v", e)
		}
	}
	b, _ := New(1)
	defer b.Close()
	if err := b.ForwardWith(context.Background(), "k", nil, DefaultForwardPolicy, nil); err == nil {
		t.Error("nil send accepted")
	}
	if err := b.ForwardWith(context.Background(), "k", func(context.Context, Event) error { return nil }, ForwardPolicy{}, nil); err == nil {
		t.Error("unbounded policy accepted")
	}
}
