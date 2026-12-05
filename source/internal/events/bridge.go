package events

import (
	"context"
	"errors"
	"sync/atomic"
	"time"
)

// ForwardPolicy bounds how long and how often one event is offered to the
// transport. After the last attempt fails the event is dropped and counted;
// periodic reconciliation (Week 10) repairs the missed notification.
type ForwardPolicy struct {
	SendTimeout time.Duration // deadline for one send attempt
	Attempts    int           // total attempts per event, 1..5
	Backoff     time.Duration // wait before the second attempt; doubles after
}

// DefaultForwardPolicy: 2 s per attempt, 3 attempts, 100 ms then 200 ms
// backoff, so one event occupies the worker for at most about 6.3 s.
var DefaultForwardPolicy = ForwardPolicy{SendTimeout: 2 * time.Second, Attempts: 3, Backoff: 100 * time.Millisecond}

// ForwardStats counts forwarding outcomes. Safe for concurrent reads.
type ForwardStats struct {
	Sent, Retried, Dropped atomic.Uint64
}

// Forward is an assessed adapter loop. The send callback uses the student's
// current transport; in the final system it MUST authenticate/encrypt peer traffic.
func (b *Bus) Forward(ctx context.Context, topic string, send func(context.Context, Event) error) error {
	return b.ForwardWith(ctx, topic, send, DefaultForwardPolicy, nil)
}

// ForwardWith runs one forwarding worker: it subscribes once, cancels the
// subscription on return, and offers each event to send with a finite
// deadline and a bounded number of retries. It returns nil when the bus is
// closed and ctx.Err() when the context is cancelled. The caller owns the
// number of workers and waits for them during shutdown.
func (b *Bus) ForwardWith(ctx context.Context, topic string, send func(context.Context, Event) error, p ForwardPolicy, stats *ForwardStats) error {
	if send == nil {
		return errors.New("send callback required")
	}
	if p.SendTimeout <= 0 || p.Attempts < 1 || p.Attempts > 5 || p.Backoff < 0 {
		return errors.New("invalid forward policy")
	}
	if stats == nil {
		stats = &ForwardStats{}
	}
	sub, err := b.Subscribe(topic)
	if err != nil {
		return err
	}
	defer sub.Cancel()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case e, ok := <-sub.C:
			if !ok {
				return nil // bus closed or subscription cancelled
			}
			if !deliver(ctx, e, send, p, stats) && ctx.Err() != nil {
				return ctx.Err()
			}
		}
	}
}

// deliver makes up to p.Attempts bounded attempts and reports success.
func deliver(ctx context.Context, e Event, send func(context.Context, Event) error, p ForwardPolicy, stats *ForwardStats) bool {
	wait := p.Backoff
	for attempt := 1; attempt <= p.Attempts; attempt++ {
		sendCtx, cancel := context.WithTimeout(ctx, p.SendTimeout)
		err := send(sendCtx, e)
		cancel()
		if err == nil {
			stats.Sent.Add(1)
			return true
		}
		if attempt == p.Attempts || ctx.Err() != nil {
			break
		}
		stats.Retried.Add(1)
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			stats.Dropped.Add(1)
			return false
		case <-t.C:
		}
		wait *= 2
	}
	stats.Dropped.Add(1)
	return false
}
