package config

import (
	"flag"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"time"
)

// Config is process-local. Ports must differ between simultaneously running nodes.
type Config struct {
	ID      string
	HTTP    string
	TCP     string
	UDP     string
	GRPC    string
	Seed    string
	Timeout time.Duration

	// Week 6: local event bus and peer notification.
	EventBuffer int      // capacity of each subscriber queue; 0 means 64
	Notify      []string // CW1 TCP addresses that receive file.added notifications

	// Week 7: verified file storage. Data is the node's own data directory;
	// file content lives in Data/files. Empty keeps the CW1 metadata-only mode.
	Data         string
	MaxFileBytes int64
}

// Parse is provided infrastructure; students implement Validate.
func Parse(args []string, out io.Writer) (Config, error) {
	var c Config
	f := flag.NewFlagSet("node", flag.ContinueOnError)
	f.SetOutput(out)
	f.StringVar(&c.ID, "id", "node-a", "unique local node ID")
	f.StringVar(&c.HTTP, "http", "127.0.0.1:8081", "HTTP listen address")
	f.StringVar(&c.TCP, "tcp", "", "Week 4: TCP address; empty disables")
	f.StringVar(&c.UDP, "udp", "", "Week 4: UDP address; empty disables")
	f.StringVar(&c.GRPC, "grpc", "", "Week 5: gRPC address; empty disables")
	f.StringVar(&c.Seed, "seed", "", "Week 3: synthetic metadata JSON file")
	f.DurationVar(&c.Timeout, "timeout", 2*time.Second, "network operation timeout")
	f.IntVar(&c.EventBuffer, "event-buffer", 64, "Week 6: subscriber queue capacity (1..1024)")
	f.Func("notify", "Week 6: TCP address of a peer to notify about file.added (repeatable)", func(v string) error {
		c.Notify = append(c.Notify, v)
		return nil
	})
	f.StringVar(&c.Data, "data", "", "Week 7: node data directory (enables file storage)")
	f.Int64Var(&c.MaxFileBytes, "max-file-bytes", DefaultMaxFileBytes, "Week 7: largest accepted file in bytes")
	if err := f.Parse(args); err != nil {
		return c, err
	}
	if len(f.Args()) != 0 {
		return c, fmt.Errorf("unexpected arguments: %v", f.Args())
	}
	return c, c.Validate()
}

// ValidID and ValidAddress are small supplied helpers, also reused by later models.
var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

func ValidID(s string) bool { return idPattern.MatchString(s) }

func ValidAddress(s string) bool {
	h, p, e := net.SplitHostPort(s)
	if e != nil || h == "" {
		return false
	}
	n, e := strconv.Atoi(p)
	if e != nil || n < 1 || n > 65535 {
		return false
	}
	// Restrict this teaching scaffold to loopback. This is not authentication.
	return h == "localhost" || (net.ParseIP(h) != nil && net.ParseIP(h).IsLoopback())
}

// File size limits (Week 7).
const (
	DefaultMaxFileBytes int64 = 10 << 20
	MaxFileLimit        int64 = 100 << 20
)

// Storage reports whether the node stores file content (Week 7).
func (c Config) Storage() bool { return c.Data != "" }

func (c Config) Validate() error {
	if !ValidID(c.ID) {
		return fmt.Errorf("invalid node ID: %q", c.ID)
	}

	if !ValidAddress(c.HTTP) {
		return fmt.Errorf("invalid HTTP address: %q", c.HTTP)
	}

	if c.Timeout <= 0 || c.Timeout > 30*time.Second {
		return fmt.Errorf("invalid timeout: %s", c.Timeout)
	}

	optional := []struct {
		name    string
		address string
	}{
		{"TCP", c.TCP},
		{"UDP", c.UDP},
		{"gRPC", c.GRPC},
	}

	for _, item := range optional {
		if item.address != "" && !ValidAddress(item.address) {
			return fmt.Errorf("invalid %s address: %q", item.name, item.address)
		}
	}

	if c.EventBuffer < 0 || c.EventBuffer > 1024 { // 0 = default (64)
		return fmt.Errorf("invalid event buffer: %d (1..1024)", c.EventBuffer)
	}
	if c.Data != "" {
		if c.Seed != "" {
			return fmt.Errorf("-seed and -data cannot be combined: with storage the catalogue comes from stored files")
		}
		if c.MaxFileBytes < 1 || c.MaxFileBytes > MaxFileLimit {
			return fmt.Errorf("invalid -max-file-bytes: %d (1..%d)", c.MaxFileBytes, MaxFileLimit)
		}
	}
	if len(c.Notify) > 8 {
		return fmt.Errorf("at most 8 -notify peers")
	}
	for _, a := range c.Notify {
		if !ValidAddress(a) {
			return fmt.Errorf("invalid -notify address: %q", a)
		}
	}

	return nil
}
