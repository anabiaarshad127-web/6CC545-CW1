package app

// Week 6 integration tests: the bus is wired into the real node.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/ipc"
)

// freeAddr returns a loopback address that is free now. Ports come from
// 20000-31999, below the usual ephemeral range (Linux 32768-60999, Windows
// and macOS 49152-65535), so an outgoing connection of a node that is
// already running cannot take a port reserved for a node started later.
var (
	portsMu sync.Mutex
	issued  = map[int]bool{} // never hand out the same port twice in one test binary
)

func freeAddr(t *testing.T) string {
	t.Helper()
	portsMu.Lock()
	defer portsMu.Unlock()
	for i := 0; i < 500; i++ {
		port := 20000 + rand.IntN(12000)
		if issued[port] {
			continue
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		addr := ln.Addr().String()
		ln.Close()
		issued[port] = true
		return addr
	}
	t.Fatal("no free loopback port found")
	return ""
}

// runNode starts a node with Run and returns a stop function that waits for
// Run to return (bounded).
func runNode(t *testing.T, args ...string) func() {
	t.Helper()
	c, err := config.Parse(args, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp, err := http.Get("http://" + c.HTTP + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("node %s did not become healthy: %v", c.ID, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("%s stopped with %v", c.ID, err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s did not stop within 5s", c.ID)
		}
	}
}

type eventsView struct {
	Events []struct{ ID, Kind, Origin, Name string }
	Stats  map[string]any
}

func getEvents(t *testing.T, base, kind string) eventsView {
	t.Helper()
	resp, err := http.Get(base + "/v1/events?kind=" + kind)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var v eventsView
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func postFile(t *testing.T, base, body string) int {
	t.Helper()
	resp, err := http.Post(base+"/v1/files", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

const fileJSON = `{"name":"%s","size":12,"sha256":"%s","modified_unix":1700000000}`

var hash64 = strings.Repeat("ab", 32)

// An application operation (POST /v1/files) reaches both consumers on node A
// and, through the TCP Forward adapter, node B. A rejected operation
// publishes nothing. B does not forward the event back.
func TestWeek06_ApplicationEventReachesConsumersAndPeer(t *testing.T) {
	aHTTP, bHTTP, aTCP, bTCP := freeAddr(t), freeAddr(t), freeAddr(t), freeAddr(t)
	stopB := runNode(t, "-id=node-b", "-http="+bHTTP, "-tcp="+bTCP, "-notify="+aTCP)
	defer stopB()
	stopA := runNode(t, "-id=node-a", "-http="+aHTTP, "-tcp="+aTCP, "-notify="+bTCP)
	defer stopA()
	a, b := "http://"+aHTTP, "http://"+bHTTP

	if code := postFile(t, a, fmt.Sprintf(fileJSON, "../bad", hash64)); code != http.StatusBadRequest {
		t.Fatalf("invalid metadata: %d", code)
	}
	if code := postFile(t, a, fmt.Sprintf(fileJSON, "notes.txt", hash64)); code != http.StatusCreated {
		t.Fatalf("register: %d", code)
	}
	waitFor(t, "node-a counter consumer", func() bool { return len(getEvents(t, a, KindFileAdded).Events) == 1 })
	local := getEvents(t, a, KindFileAdded)
	if e := local.Events[0]; e.Origin != "node-a" || e.Name != "notes.txt" {
		t.Fatalf("local event %+v", e)
	}
	if local.Stats["queue_delivered"].(float64) != 3 { // audit, counter and the Forward worker
		t.Fatalf("expected the two consumers and the forward worker to receive it: %v", local.Stats)
	}
	waitFor(t, "node-b receives the notification", func() bool { return len(getEvents(t, b, KindPeerFileAdded).Events) == 1 })
	remote := getEvents(t, b, KindPeerFileAdded).Events[0]
	if remote.ID != local.Events[0].ID || remote.Origin != "node-a" {
		t.Fatalf("ID or origin not preserved: %+v", remote)
	}
	// No loop: B never re-forwards, and A never receives its own event back.
	time.Sleep(200 * time.Millisecond)
	if n := len(getEvents(t, a, KindPeerFileAdded).Events); n != 0 {
		t.Fatalf("event came back to its origin %d times", n)
	}
	if fwd := getEvents(t, b, "").Stats["forward_sent"].(float64); fwd != 0 {
		t.Fatalf("node-b forwarded a received event (%v)", fwd)
	}
}

// A duplicate notification (a retry, or a replay) is published only once.
func TestWeek06_DuplicateNotificationIgnored(t *testing.T) {
	h, tcp := freeAddr(t), freeAddr(t)
	stop := runNode(t, "-id=node-b", "-http="+h, "-tcp="+tcp)
	defer stop()
	text := `cw2-event {"ID":"node-a-x-1","Kind":"file.added","Origin":"node-a","Name":"f.txt"}`
	for i := 0; i < 3; i++ {
		m := ipc.Message{Version: ipc.Version, RequestID: fmt.Sprintf("dup%d", i), NodeID: "node-a", Text: text}
		if _, err := ipc.SendTCP(context.Background(), tcp, m, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "first copy", func() bool { return len(getEvents(t, "http://"+h, KindPeerFileAdded).Events) >= 1 })
	time.Sleep(100 * time.Millisecond)
	if n := len(getEvents(t, "http://"+h, KindPeerFileAdded).Events); n != 1 {
		t.Fatalf("duplicate notifications published %d times", n)
	}
}

// The peer is down: the HTTP request still succeeds at once, the Forward
// worker retries a bounded number of times and counts a drop, and the node
// still shuts down cleanly.
func TestWeek06_FailedPeerSendIsBoundedAndCounted(t *testing.T) {
	h, dead := freeAddr(t), freeAddr(t) // nothing listens on dead
	stop := runNode(t, "-id=node-a", "-http="+h, "-notify="+dead, "-timeout=200ms")
	start := time.Now()
	if code := postFile(t, "http://"+h, fmt.Sprintf(fileJSON, "x.txt", hash64)); code != http.StatusCreated {
		t.Fatalf("register: %d", code)
	}
	if el := time.Since(start); el > time.Second {
		t.Fatalf("publisher waited %s for the unreachable peer", el)
	}
	waitFor(t, "forward drop counted", func() bool {
		return getEvents(t, "http://"+h, "").Stats["forward_dropped"].(float64) == 1
	})
	if st := getEvents(t, "http://"+h, "").Stats; st["forward_retried"].(float64) != 2 || st["forward_sent"].(float64) != 0 {
		t.Fatalf("stats %v", st)
	}
	stop()
}
