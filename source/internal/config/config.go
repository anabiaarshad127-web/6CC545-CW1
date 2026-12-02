package config

import (
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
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

	// Week 8: deployment. Listen addresses (HTTP, GRPC) say where this process
	// accepts connections; advertised addresses say where other nodes should
	// connect. PeerSeeds are bootstrap candidates, not an authenticated list.
	HTTPAdvertise string // URL, e.g. http://node-a:8080
	GRPCAdvertise string // host:port, e.g. node-a:9090
	PeerSeeds     []string
}

// Parse is provided infrastructure; students implement Validate.
// Week 8: values come from command-line flags, then environment variables,
// then the documented local defaults (an explicit flag always wins).
func Parse(args []string, out io.Writer) (Config, error) {
	return ParseEnv(args, out, os.Getenv)
}

// ParseEnv is Parse with an injectable environment (used by tests).
func ParseEnv(args []string, out io.Writer, getenv func(string) string) (Config, error) {
	var c Config
	env := func(key, def string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return def
	}
	f := flag.NewFlagSet("node", flag.ContinueOnError)
	f.SetOutput(out)
	f.StringVar(&c.ID, "id", env("NODE_ID", "node-a"), "unique local node ID (env NODE_ID)")
	f.StringVar(&c.HTTP, "http", env("HTTP_ADDR", "127.0.0.1:8081"), "HTTP listen address (env HTTP_ADDR)")
	f.StringVar(&c.TCP, "tcp", "", "Week 4: TCP address; empty disables")
	f.StringVar(&c.UDP, "udp", "", "Week 4: UDP address; empty disables")
	f.StringVar(&c.GRPC, "grpc", env("GRPC_ADDR", ""), "Week 5: gRPC address; empty disables (env GRPC_ADDR)")
	f.StringVar(&c.Seed, "seed", "", "Week 3: synthetic metadata JSON file")
	f.DurationVar(&c.Timeout, "timeout", 2*time.Second, "network operation timeout")
	f.IntVar(&c.EventBuffer, "event-buffer", 64, "Week 6: subscriber queue capacity (1..1024)")
	f.Func("notify", "Week 6: TCP address of a peer to notify about file.added (repeatable)", func(v string) error {
		c.Notify = append(c.Notify, v)
		return nil
	})
	f.StringVar(&c.Data, "data", env("DATA_DIR", ""), "Week 7: node data directory (enables file storage; env DATA_DIR)")
	maxDefault := DefaultMaxFileBytes
	if v := getenv("MAX_FILE_BYTES"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return c, fmt.Errorf("invalid MAX_FILE_BYTES: %q", v)
		}
		maxDefault = n
	}
	f.Int64Var(&c.MaxFileBytes, "max-file-bytes", maxDefault, "Week 7: largest accepted file in bytes (env MAX_FILE_BYTES)")
	f.StringVar(&c.HTTPAdvertise, "http-advertise", env("HTTP_ADVERTISE", ""), "Week 8: URL other nodes use for this node's API (env HTTP_ADVERTISE)")
	f.StringVar(&c.GRPCAdvertise, "grpc-advertise", env("GRPC_ADVERTISE", ""), "Week 8: host:port other nodes use for gRPC (env GRPC_ADVERTISE)")
	seeds := env("PEER_SEEDS", "")
	f.StringVar(&seeds, "peer-seeds", seeds, "Week 8: comma-separated bootstrap peer addresses (env PEER_SEEDS)")
	if err := f.Parse(args); err != nil {
		return c, err
	}
	if len(f.Args()) != 0 {
		return c, fmt.Errorf("unexpected arguments: %v", f.Args())
	}
	for _, s := range strings.Split(seeds, ",") {
		if s = strings.TrimSpace(s); s != "" {
			c.PeerSeeds = append(c.PeerSeeds, s)
		}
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

	// Week 8: the CW1 loopback rule stays the default; deployment mode
	// (a non-loopback listener) is checked separately in validateDeployment.
	listenOK := ValidAddress
	if c.Container() {
		listenOK = ValidListenAddress
	}
	if !listenOK(c.HTTP) {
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
		ok := ValidAddress
		if item.name == "gRPC" {
			ok = listenOK
		}
		if item.address != "" && !ok(item.address) {
			return fmt.Errorf("invalid %s address: %q", item.name, item.address)
		}
	}

	if c.EventBuffer < 0 || c.EventBuffer > 1024 { // 0 = default (64)
		return fmt.Errorf("invalid event buffer: %d (1..1024)", c.EventBuffer)
	}
	if err := c.validateDeployment(); err != nil {
		return err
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

// Week 8 deployment rules.

var labHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// validHostPort checks host:port where host is an IP or a lowercase lab DNS
// name and the port is 1..65535. allowUnspecified permits 0.0.0.0 / [::]
// (a listen address), which is never valid as an advertised destination.
func validHostPort(s string, allowUnspecified bool) bool {
	h, p, err := net.SplitHostPort(s)
	if err != nil || h == "" || len(h) > 253 {
		return false
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return false
	}
	if ip := net.ParseIP(h); ip != nil {
		return allowUnspecified || !ip.IsUnspecified()
	}
	return labHost.MatchString(h)
}

// ValidListenAddress accepts any IP (including 0.0.0.0) or lab host name.
func ValidListenAddress(s string) bool { return validHostPort(s, true) }

// ValidAdvertisedAddress accepts host:port that another node can dial.
func ValidAdvertisedAddress(s string) bool { return validHostPort(s, false) }

// ValidAdvertisedURL accepts scheme://host:port with no path, query,
// fragment or user information.
func ValidAdvertisedURL(s, scheme string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != scheme || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return false
	}
	return u.Port() != "" && ValidAdvertisedAddress(u.Host)
}

// Container reports whether the node listens beyond loopback (deployment
// mode). The CW1 loopback rule still applies to every other node.
func (c Config) Container() bool {
	return (c.HTTP != "" && !ValidAddress(c.HTTP)) || (c.GRPC != "" && !ValidAddress(c.GRPC))
}

// AddressRule returns the rule for peer addresses stored in the registry:
// loopback only, as in CW1, unless the node runs in deployment mode.
func (c Config) AddressRule() func(string) bool {
	if c.Container() {
		return ValidAdvertisedAddress
	}
	return ValidAddress
}

func (c Config) validateDeployment() error {
	if !c.Container() {
		if c.HTTPAdvertise != "" && !ValidAdvertisedURL(c.HTTPAdvertise, "http") {
			return fmt.Errorf("invalid HTTP_ADVERTISE: %q", c.HTTPAdvertise)
		}
		for _, s := range c.PeerSeeds {
			if !ValidAddress(s) {
				return fmt.Errorf("invalid PEER_SEEDS entry %q: local mode allows loopback addresses only", s)
			}
		}
		return nil
	}
	// Deployment mode: listen addresses may be any interface, but the node
	// must own a data directory and advertise real destinations.
	if !ValidListenAddress(c.HTTP) || (c.GRPC != "" && !ValidListenAddress(c.GRPC)) {
		return fmt.Errorf("invalid listen address")
	}
	if c.Data == "" {
		return fmt.Errorf("listening beyond loopback requires DATA_DIR")
	}
	if !ValidAdvertisedURL(c.HTTPAdvertise, "http") {
		return fmt.Errorf("HTTP_ADVERTISE must be http://host:port with a real host (got %q)", c.HTTPAdvertise)
	}
	if c.GRPC != "" && !ValidAdvertisedAddress(c.GRPCAdvertise) {
		return fmt.Errorf("GRPC_ADVERTISE must be host:port with a real host (got %q)", c.GRPCAdvertise)
	}
	if c.TCP != "" || c.UDP != "" {
		// CW1 sockets stay in their closed loopback scope.
		if (c.TCP != "" && !ValidAddress(c.TCP)) || (c.UDP != "" && !ValidAddress(c.UDP)) {
			return fmt.Errorf("TCP and UDP stay loopback-only in deployment mode")
		}
	}
	if len(c.PeerSeeds) > 8 {
		return fmt.Errorf("at most 8 PEER_SEEDS")
	}
	for _, s := range c.PeerSeeds {
		if !ValidAdvertisedAddress(s) {
			return fmt.Errorf("invalid PEER_SEEDS entry: %q", s)
		}
	}
	return nil
}
