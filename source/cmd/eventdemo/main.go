// eventdemo shows the Week 6 bus policy in one process: two fast
// subscribers, one deliberately slow subscriber, cancellation and shutdown.
// It uses synthetic event names only.
package main

import (
	"flag"
	"fmt"
	"os"
	"sync"
	"time"

	"example.edu/6cc545/cw1/internal/events"
)

func main() {
	n := flag.Int("events", 20, "events to publish (1..1000)")
	capacity := flag.Int("capacity", 4, "queue capacity per subscriber")
	flag.Parse()
	if *n < 1 || *n > 1000 {
		fmt.Fprintln(os.Stderr, "events must be 1..1000")
		os.Exit(2)
	}
	bus, err := events.New(*capacity)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	subscribe := func() *events.Subscription {
		s, err := bus.Subscribe("file.added")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return s
	}
	a, b, slow := subscribe(), subscribe(), subscribe()
	var wg sync.WaitGroup
	counts := make([]int, 3)
	release := make(chan struct{})
	for i, s := range []*events.Subscription{a, b, slow} {
		wg.Add(1)
		go func(i int, s *events.Subscription) {
			defer wg.Done()
			if i == 2 {
				<-release // the slow subscriber does not read until publishing ends
			}
			for range s.C {
				counts[i]++
			}
		}(i, s)
	}
	var total events.Delivery
	start := time.Now()
	for i := 1; i <= *n; i++ {
		d, err := bus.Publish(events.Event{ID: fmt.Sprintf("demo-%d", i), Kind: "file.added", Origin: "demo", Name: fmt.Sprintf("file-%02d.txt", i)})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		total.Delivered += d.Delivered
		total.Dropped += d.Dropped
		time.Sleep(time.Millisecond) // give the fast subscribers time to read
	}
	elapsed := time.Since(start)
	b.Cancel()
	b.Cancel() // idempotent
	close(release)
	_ = bus.Close()
	_ = bus.Close() // idempotent
	wg.Wait()
	_, err = bus.Publish(events.Event{ID: "late", Kind: "file.added", Origin: "demo", Name: "late.txt"})
	fmt.Printf("published=%d capacity=%d publish_time=%s\n", *n, *capacity, elapsed.Round(time.Millisecond))
	fmt.Printf("subscriber A received %d, subscriber B received %d, slow subscriber received %d\n", counts[0], counts[1], counts[2])
	fmt.Printf("queue delivered=%d dropped=%d (all drops belong to the slow subscriber)\n", total.Delivered, total.Dropped)
	fmt.Printf("after Close: publish error=%v\n", err)
}
