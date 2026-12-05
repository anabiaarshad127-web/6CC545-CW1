package ipc

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// startTCP runs ServeTCP on a free loopback port and stops it at test end.
func startTCP(t *testing.T, timeout time.Duration) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ServeTCP(ctx, ln, "node-b", timeout, nil) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("ServeTCP did not stop within 3s")
		}
	})
	return ln.Addr().String()
}

// CW1 feedback: one idle client must not delay another client.
func TestCW1Fix_IdleClientDoesNotBlockOthers(t *testing.T) {
	addr := startTCP(t, 2*time.Second)
	idle, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	ack, err := SendTCP(context.Background(), addr, Message{1, "r1", "node-a", "hello"}, time.Second)
	if err != nil || ack.Receiver != "node-b" {
		t.Fatalf("ack=%+v err=%v", ack, err)
	}
	if d := time.Since(start); d > 300*time.Millisecond {
		t.Fatalf("message served after %s behind an idle client", d)
	}
}

// The marker's live check: 64 idle connections are opened, then one valid
// message is sent with a 5 s client timeout. It must be acknowledged (one
// attempt, no retry), and the idle connections must be closed by the server.
func TestCW1Fix_64IdleConnectionsThenValidMessage(t *testing.T) {
	addr := startTCP(t, 2*time.Second) // node default timeout
	var idle []net.Conn
	for i := 0; i < 64; i++ {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		idle = append(idle, c)
	}
	defer func() {
		for _, c := range idle {
			c.Close()
		}
	}()
	time.Sleep(50 * time.Millisecond)

	start := time.Now()
	ack, err := SendTCP(context.Background(), addr, Message{1, "r2", "node-a", "hello"}, 5*time.Second)
	took := time.Since(start)
	if err != nil || ack.Receiver != "node-b" {
		t.Fatalf("valid message failed after %s: ack=%+v err=%v", took, ack, err)
	}
	if took > 2500*time.Millisecond {
		t.Fatalf("valid message took %s; idle connections held the slots too long", took)
	}
	t.Logf("valid message acknowledged after %s with 64 idle connections open", took.Round(time.Millisecond))

	// Every idle connection is closed by the server within 3 s (first-byte limit).
	deadline := time.Now().Add(3 * time.Second)
	closed := 0
	buf := make([]byte, 1)
	for _, c := range idle {
		_ = c.SetReadDeadline(deadline)
		if _, err := c.Read(buf); err == io.EOF || (err != nil && !isTimeout(err)) {
			closed++
		}
	}
	if closed != len(idle) {
		t.Fatalf("server closed %d of %d idle connections within 3s", closed, len(idle))
	}
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

// At most MaxTCPConns connections are served at once; the rest wait.
func TestCW1Fix_ConcurrencyIsBounded(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inside := make(chan struct{}, 2*MaxTCPConns)
	release := make(chan struct{})
	go func() {
		_ = ServeTCP(ctx, ln, "node-b", 5*time.Second, func(Message) {
			inside <- struct{}{}
			<-release
		})
	}()
	results := make(chan error, MaxTCPConns+8)
	for i := 0; i < MaxTCPConns+8; i++ {
		go func() {
			_, err := SendTCP(context.Background(), ln.Addr().String(), Message{1, "r", "node-a", "x"}, 4*time.Second)
			results <- err
		}()
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(inside); n != MaxTCPConns {
		t.Fatalf("%d handlers running at once, want exactly %d", n, MaxTCPConns)
	}
	close(release)
	for i := 0; i < MaxTCPConns+8; i++ {
		if err := <-results; err != nil {
			t.Fatalf("queued client failed: %v", err)
		}
	}
}

// Shutdown closes live connections and returns without waiting for timeouts.
func TestCW1Fix_ShutdownWithIdleConnections(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ServeTCP(ctx, ln, "node-b", 10*time.Second, nil) }()
	for i := 0; i < 5; i++ {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("ServeTCP hung on shutdown with idle connections")
	}
	t.Logf("stopped in %s", time.Since(start).Round(time.Millisecond))
}

// CW1 feedback: message text must be 1-512 bytes of UTF-8.
func TestCW1Fix_TextLengthRule(t *testing.T) {
	cases := []struct {
		name string
		text string
		ok   bool
	}{
		{"one byte", "a", true},
		{"exactly 512 bytes", strings.Repeat("a", 512), true},
		{"513 bytes", strings.Repeat("a", 513), false},
		{"600 characters (marker case)", strings.Repeat("x", 600), false},
		{"256 two-byte runes = 512 bytes", strings.Repeat("é", 256), true},
		{"257 two-byte runes = 514 bytes", strings.Repeat("é", 257), false},
		{"empty", "", false},
		{"invalid UTF-8", "\xff", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Message{1, "r", "node-a", c.text}.Validate()
			if (err == nil) != c.ok {
				t.Fatalf("Validate(%d bytes) = %v, want ok=%v", len(c.text), err, c.ok)
			}
		})
	}
	// The server applies the same rule: a 600-byte text is not acknowledged.
	addr := startTCP(t, time.Second)
	m := Message{1, "r-long", "node-a", strings.Repeat("x", 600)}
	if _, err := SendTCP(context.Background(), addr, m, time.Second); err == nil {
		t.Fatal("client sent a 600-byte message")
	}
}
