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

	// Week 9: security. Files are read at startup; invalid or missing
	// material stops the node before any listener opens.
	SecurityMode                       string // "", "required" or "insecure-lab"
	TLSCertFile, TLSKeyFile, CAFile    string
	JWTKeyFile, JWTIssuer, JWTAudience string
	PeerHTTP, PeerHTTPAdvertise        string   // mutual-TLS peer listener and its URL
	PeerAllow                          []string // enrolled peer identities

	// Week 10: membership and reconciliation (secure mode with storage and
	// the peer listener). Liveness uses local receive time only.
	Heartbeat    time.Duration // announcement interval
	MemberTTL    time.Duration // expiry after the last accepted announcement
	SyncInterval time.Duration // periodic anti-entropy
	SyncWorkers  int           // concurrent peer reconciliations
}

// Week 10 defaults: heartbeat 1 s and expiry 4 s detect a stopped peer in
// about 4 to 5 s (one TTL plus up to one expiry tick); anti-entropy every 5 s
// with 2 workers.
const (
	DefaultHeartbeat    = time.Second
	DefaultMemberTTL    = 4 * time.Second
	DefaultSyncInterval = 5 * time.Second
	DefaultSyncWorkers  = 2
)

// Cluster reports whether membership and reconciliation run (Week 10).
func (c Config) Cluster() bool { return c.Secure() && c.PeerHTTP != "" && c.Data != "" }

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
	f.StringVar(&c.SecurityMode, "security-mode", env("SECURITY_MODE", ""), "Week 9: required or insecure-lab (env SECURITY_MODE)")
	f.StringVar(&c.TLSCertFile, "tls-cert", env("TLS_CERT_FILE", ""), "Week 9: node certificate (env TLS_CERT_FILE)")
	f.StringVar(&c.TLSKeyFile, "tls-key", env("TLS_KEY_FILE", ""), "Week 9: node private key (env TLS_KEY_FILE)")
	f.StringVar(&c.CAFile, "ca", env("CA_FILE", ""), "Week 9: trusted CA bundle (env CA_FILE)")
	f.StringVar(&c.JWTKeyFile, "jwt-key", env("JWT_KEY_FILE", ""), "Week 9: HS256 key file (env JWT_KEY_FILE)")
	f.StringVar(&c.JWTIssuer, "jwt-issuer", env("JWT_ISSUER", "cw2-lab"), "Week 9: expected issuer (env JWT_ISSUER)")
	f.StringVar(&c.JWTAudience, "jwt-audience", env("JWT_AUDIENCE", "cw2-api"), "Week 9: expected audience (env JWT_AUDIENCE)")
	f.StringVar(&c.PeerHTTP, "peer-http", env("PEER_HTTP_ADDR", ""), "Week 9: mutual-TLS peer listener (env PEER_HTTP_ADDR)")
	f.StringVar(&c.PeerHTTPAdvertise, "peer-http-advertise", env("PEER_HTTP_ADVERTISE", ""), "Week 9: peer listener URL (env PEER_HTTP_ADVERTISE)")
	durEnv := func(key string, def time.Duration) time.Duration {
		if d, err := time.ParseDuration(getenv(key)); err == nil {
			return d
		}
		return def
	}
	f.DurationVar(&c.Heartbeat, "heartbeat", durEnv("HEARTBEAT_INTERVAL", DefaultHeartbeat), "Week 10: membership announcement interval (env HEARTBEAT_INTERVAL)")
	f.DurationVar(&c.MemberTTL, "member-ttl", durEnv("MEMBER_TTL", DefaultMemberTTL), "Week 10: membership expiry (env MEMBER_TTL)")
	f.DurationVar(&c.SyncInterval, "sync-interval", durEnv("SYNC_INTERVAL", DefaultSyncInterval), "Week 10: anti-entropy interval (env SYNC_INTERVAL)")
	f.IntVar(&c.SyncWorkers, "sync-workers", DefaultSyncWorkers, "Week 10: concurrent peer reconciliations (1..8)")
	allow := env("PEER_ALLOWLIST", "")
	f.StringVar(&allow, "peer-allowlist", allow, "Week 9: comma-separated enrolled peer IDs (env PEER_ALLOWLIST)")
	seeds := env("PEER_SEEDS", "")
	f.StringVar(&seeds, "peer-seeds", seeds, "Week 8: comma-separated bootstrap peer addresses (env PEER_SEEDS)")
	if err := f.Parse(args); err != nil {
		return c, err
	}
	if len(f.Args()) != 0 {
		return c, fmt.Errorf("unexpected arguments: %v", f.Args())
	}
	for _, s := range strings.Split(allow, ",") {
		if s = strings.TrimSpace(s); s != "" {
			c.PeerAllow = append(c.PeerAllow, s)
		}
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
	if err := c.validateCluster(); err != nil {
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
	return (c.HTTP != "" && !ValidAddress(c.HTTP)) || (c.GRPC != "" && !ValidAddress(c.GRPC)) || (c.PeerHTTP != "" && !ValidAddress(c.PeerHTTP))
}

// AddressRule returns the rule for peer addresses stored in the registry:
// loopback only, as in CW1, unless the node runs in deployment mode.
func (c Config) AddressRule() func(string) bool {
	if c.Container() || c.Secure() {
		return ValidAdvertisedAddress
	}
	return ValidAddress
}

// Security modes (Week 9).
const (
	SecurityRequired    = "required"     // TLS, JWT and mutual TLS on every protected path
	SecurityInsecureLab = "insecure-lab" // the Week 8 cleartext Compose profile, closed lab only
)

// Secure reports whether TLS and JWT are configured (Week 9).
func (c Config) Secure() bool { return c.SecurityMode == SecurityRequired }

// Peer listener (Week 9): the mutual-TLS HTTPS listener for peer operations.
func (c Config) PeerListener() bool { return c.PeerHTTP != "" }

func (c Config) validateDeployment() error {
	switch c.SecurityMode {
	case "", SecurityInsecureLab, SecurityRequired:
	default:
		return fmt.Errorf("SECURITY_MODE must be %q or %q", SecurityRequired, SecurityInsecureLab)
	}
	if c.Secure() {
		return c.validateSecure()
	}
	if c.TLSCertFile != "" || c.TLSKeyFile != "" || c.CAFile != "" || c.JWTKeyFile != "" || c.PeerHTTP != "" || c.PeerHTTPAdvertise != "" || len(c.PeerAllow) > 0 {
		return fmt.Errorf("TLS, JWT and peer listener settings require SECURITY_MODE=required")
	}
	if !c.Container() {
		if c.SecurityMode == SecurityInsecureLab {
			return fmt.Errorf("SECURITY_MODE=insecure-lab is only for the deployment profile")
		}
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
	// Week 9: a cleartext non-loopback deployment must be requested
	// explicitly; otherwise the node refuses to start.
	if c.SecurityMode != SecurityInsecureLab {
		return fmt.Errorf("listening beyond loopback requires SECURITY_MODE=required (or insecure-lab for the closed Week 8 profile)")
	}
	if err := c.validateListeners(); err != nil {
		return err
	}
	if !ValidAdvertisedURL(c.HTTPAdvertise, "http") {
		return fmt.Errorf("HTTP_ADVERTISE must be http://host:port with a real host (got %q)", c.HTTPAdvertise)
	}
	for _, s := range c.PeerSeeds {
		if !ValidAdvertisedAddress(s) {
			return fmt.Errorf("invalid PEER_SEEDS entry: %q", s)
		}
	}
	return nil
}

// validateListeners holds the rules common to both deployment profiles.
func (c Config) validateListeners() error {
	if !ValidListenAddress(c.HTTP) || (c.GRPC != "" && !ValidListenAddress(c.GRPC)) || (c.PeerHTTP != "" && !ValidListenAddress(c.PeerHTTP)) {
		return fmt.Errorf("invalid listen address")
	}
	if c.Data == "" {
		return fmt.Errorf("this configuration requires DATA_DIR")
	}
	if c.GRPC != "" && !ValidAdvertisedAddress(c.GRPCAdvertise) {
		return fmt.Errorf("GRPC_ADVERTISE must be host:port with a real host (got %q)", c.GRPCAdvertise)
	}
	// CW1 sockets stay in their closed loopback scope.
	if (c.TCP != "" && !ValidAddress(c.TCP)) || (c.UDP != "" && !ValidAddress(c.UDP)) {
		return fmt.Errorf("TCP and UDP stay loopback-only in deployment mode")
	}
	if len(c.PeerSeeds) > 8 {
		return fmt.Errorf("at most 8 PEER_SEEDS")
	}
	return nil
}

// validateSecure: every file is required (missing material stops startup),
// every advertised address is https or a host:port reached over mutual TLS,
// and the CW1 cleartext notification path is disabled.
func (c Config) validateSecure() error {
	for name, v := range map[string]string{"TLS_CERT_FILE": c.TLSCertFile, "TLS_KEY_FILE": c.TLSKeyFile, "CA_FILE": c.CAFile, "JWT_KEY_FILE": c.JWTKeyFile, "JWT_ISSUER": c.JWTIssuer, "JWT_AUDIENCE": c.JWTAudience} {
		if v == "" {
			return fmt.Errorf("SECURITY_MODE=required needs %s", name)
		}
	}
	if err := c.validateListeners(); err != nil {
		return err
	}
	if !ValidAdvertisedURL(c.HTTPAdvertise, "https") {
		return fmt.Errorf("HTTP_ADVERTISE must be https://host:port (got %q)", c.HTTPAdvertise)
	}
	if c.PeerHTTP != "" && !ValidAdvertisedURL(c.PeerHTTPAdvertise, "https") {
		return fmt.Errorf("PEER_HTTP_ADVERTISE must be https://host:port (got %q)", c.PeerHTTPAdvertise)
	}
	if len(c.PeerSeeds) > 0 && c.PeerHTTP == "" {
		return fmt.Errorf("PEER_SEEDS in secure mode need the peer listener (PEER_HTTP_ADDR)")
	}
	for _, s := range c.PeerSeeds {
		if !ValidAdvertisedURL(s, "https") {
			return fmt.Errorf("secure PEER_SEEDS entries are peer URLs https://host:port (got %q)", s)
		}
	}
	if (c.PeerHTTP != "" || c.GRPC != "") && len(c.PeerAllow) == 0 {
		return fmt.Errorf("PEER_ALLOWLIST is required for the peer listener and gRPC")
	}
	if len(c.PeerAllow) > 128 {
		return fmt.Errorf("PEER_ALLOWLIST is limited to 128 identities")
	}
	for _, id := range c.PeerAllow {
		if !ValidID(id) {
			return fmt.Errorf("invalid PEER_ALLOWLIST entry %q", id)
		}
	}
	if len(c.Notify) > 0 {
		return fmt.Errorf("-notify uses cleartext TCP and is disabled in secure mode; peers are notified over mutual TLS")
	}
	return nil
}

// validateCluster bounds the Week 10 timing settings. Zero values (a Config
// built in code) take the defaults in the node.
func (c Config) validateCluster() error {
	hb, ttl, si, w := c.Heartbeat, c.MemberTTL, c.SyncInterval, c.SyncWorkers
	if hb == 0 && ttl == 0 && si == 0 && w == 0 {
		return nil
	}
	if hb < 50*time.Millisecond || hb > 10*time.Second {
		return fmt.Errorf("invalid heartbeat %s (50ms..10s)", hb)
	}
	if ttl < 2*hb || ttl > time.Minute {
		return fmt.Errorf("member TTL %s must be at least two heartbeats and at most 1m", ttl)
	}
	if si < 100*time.Millisecond || si > 5*time.Minute {
		return fmt.Errorf("invalid sync interval %s (100ms..5m)", si)
	}
	if w < 1 || w > 8 {
		return fmt.Errorf("invalid sync workers %d (1..8)", w)
	}
	return nil
}
