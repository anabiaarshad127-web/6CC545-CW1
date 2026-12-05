// Package events is an assessed process-local publish/subscribe wireframe.
//
// Ownership rule (Week 6): the Bus owns every subscriber channel. Only the
// Bus closes a channel, and it does so while holding mu, the same lock that
// Publish holds while sending. A send and a close on the same channel can
// therefore never overlap, and each channel is removed from the map before it
// is closed, so it is closed at most once. Publish never blocks while holding
// mu: every send is a non-blocking select with a default branch.
package events

import (
	"errors"
	"sync"
)

var ErrNotImplemented = errors.New("TODO W06: event bus not implemented")
var ErrClosed = errors.New("event bus closed")

// Limits on event fields. Events carry metadata only, so they stay small.
const (
	MaxTopicLen = 64
	MaxFieldLen = 256
)

// Kind is the topic. ID is unique within the origin node's event history.
// Only publish metadata; never put file bodies, tokens or keys in an event.
type Event struct{ ID, Kind, Origin, Name string }
type Delivery struct{ Delivered, Dropped int }
type subscriber struct {
	topic string
	ch    chan Event
}
type Bus struct {
	mu          sync.Mutex
	capacity    int
	next        uint64
	closed      bool
	subscribers map[uint64]subscriber
}
type Subscription struct {
	C      <-chan Event
	cancel func()
}

func (s *Subscription) Cancel() {
	if s != nil && s.cancel != nil {
		s.cancel()
	}
}

// New is supplied allocation infrastructure. A bounded queue is mandatory.
func New(capacity int) (*Bus, error) {
	if capacity < 1 || capacity > 1024 {
		return nil, errors.New("capacity must be 1..1024")
	}
	return &Bus{capacity: capacity, subscribers: make(map[uint64]subscriber)}, nil
}

// ValidTopic reports whether s is an acceptable topic: 1..64 printable ASCII
// characters without spaces.
func ValidTopic(s string) bool {
	if len(s) == 0 || len(s) > MaxTopicLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

// Validate checks that an event is complete and bounded.
func (e Event) Validate() error {
	if !ValidTopic(e.Kind) {
		return errors.New("event kind must be 1..64 printable characters")
	}
	if e.ID == "" || e.Origin == "" || e.Name == "" {
		return errors.New("event ID, origin and name are required")
	}
	if len(e.ID) > MaxFieldLen || len(e.Origin) > MaxFieldLen || len(e.Name) > MaxFieldLen {
		return errors.New("event field too long")
	}
	return nil
}

// Subscribe registers an independent bounded queue for one topic. Each
// subscriber gets its own channel, so two subscribers both receive every
// event (fan-out), unlike two readers sharing one channel (work sharing).
func (b *Bus) Subscribe(topic string) (*Subscription, error) {
	if !ValidTopic(topic) {
		return nil, errors.New("topic must be 1..64 printable characters")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, ErrClosed
	}
	b.next++
	id := b.next
	ch := make(chan Event, b.capacity)
	b.subscribers[id] = subscriber{topic: topic, ch: ch}
	var once sync.Once
	return &Subscription{C: ch, cancel: func() {
		once.Do(func() { b.remove(id) })
	}}, nil
}

// remove deletes and closes one subscriber channel. It is safe after Close:
// Close already emptied the map, so the channel is not closed twice. Events
// still buffered in the channel can be drained by the subscriber after
// cancellation; the closed channel then reports ok=false.
func (b *Bus) remove(id uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s, ok := b.subscribers[id]; ok {
		delete(b.subscribers, id)
		close(s.ch)
	}
}

// Publish offers a copy of e to every subscriber of e.Kind. A full queue drops
// the new event for that subscriber only (drop-newest); other subscribers
// still receive it. The returned counts are exact for this call. Delivered
// means "accepted into the queue", not "processed by the consumer".
func (b *Bus) Publish(e Event) (Delivery, error) {
	if err := e.Validate(); err != nil {
		return Delivery{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return Delivery{}, ErrClosed
	}
	var d Delivery
	for _, s := range b.subscribers {
		if s.topic != e.Kind {
			continue
		}
		select {
		case s.ch <- e: // Event holds only strings, so the value is an independent copy
			d.Delivered++
		default:
			d.Dropped++
		}
	}
	return d, nil
}

// Close marks the bus closed, closes every subscriber channel once and empties
// the map. Repeated Close returns nil.
func (b *Bus) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	for id, s := range b.subscribers {
		delete(b.subscribers, id)
		close(s.ch)
	}
	return nil
}

// Subscribers returns the number of active subscriptions (diagnostics).
func (b *Bus) Subscribers() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subscribers)
}
