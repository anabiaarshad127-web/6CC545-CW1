package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/events"
	"example.edu/6cc545/cw1/internal/httpapi"
	"example.edu/6cc545/cw1/internal/rpcfiles"
	"example.edu/6cc545/cw1/internal/security"
	"example.edu/6cc545/cw1/internal/state"
)

// Week 9 limits.
const (
	// PeerTokenTTL is the lifetime of the reader token a node issues for
	// its own peer calls. Short, because the token is a bearer credential.
	PeerTokenTTL = 2 * time.Minute
	// maxKeyFile bounds the JWT key file read at startup.
	maxKeyFile = 4096
	// maxPeerBody bounds every JSON body on the peer listener.
	maxPeerBody = 4096
)

// secureKit holds everything SECURITY_MODE=required needs. It is built once
// at startup; any missing or invalid material stops the node before a
// listener opens, and there is no cleartext fallback anywhere.
type secureKit struct {
	id      string
	timeout time.Duration

	apiTLS  *tls.Config // client API: server certificate, JWT for callers
	peerTLS *tls.Config // gRPC and peer HTTPS: client certificates required
	base    *tls.Config // client side: own certificate, CA, verification on

	validator security.TokenValidator
	allow     map[string]bool

	rpc *rpcfiles.SecureClient

	mu      sync.Mutex
	clients map[string]*http.Client // one per expected peer identity
	hello   *http.Client            // enrolled-identity check only, no token
}

func newSecureKit(c config.Config) (*secureKit, error) {
	self, err := security.LocalIdentity(c.TLSCertFile)
	if err != nil {
		return nil, fmt.Errorf("read node certificate identity: %w", err)
	}
	if self != c.ID {
		return nil, fmt.Errorf("node certificate identity %q does not match NODE_ID %q", self, c.ID)
	}
	apiTLS, err := security.ServerTLS(c.TLSCertFile, c.TLSKeyFile, c.CAFile, false)
	if err != nil {
		return nil, fmt.Errorf("client API TLS: %w", err)
	}
	peerTLS, err := security.ServerTLS(c.TLSCertFile, c.TLSKeyFile, c.CAFile, true)
	if err != nil {
		return nil, fmt.Errorf("peer TLS: %w", err)
	}
	// The server name is replaced per call with the host actually dialled.
	base, err := security.ClientTLS(c.TLSCertFile, c.TLSKeyFile, c.CAFile, "peer")
	if err != nil {
		return nil, fmt.Errorf("peer client TLS: %w", err)
	}
	key, err := readKeyFile(c.JWTKeyFile)
	if err != nil {
		return nil, err
	}
	k := &secureKit{
		id: c.ID, timeout: c.Timeout,
		apiTLS: apiTLS, peerTLS: peerTLS, base: base,
		validator: security.TokenValidator{Key: key, Issuer: c.JWTIssuer, Audience: c.JWTAudience},
		allow:     map[string]bool{},
		clients:   map[string]*http.Client{},
	}
	for _, id := range c.PeerAllow {
		k.allow[id] = true
	}
	k.rpc = &rpcfiles.SecureClient{Base: base, Token: k.peerToken, Allow: k.allowed}
	k.hello = k.newClient(func(cs tls.ConnectionState) error {
		id, err := security.VerifiedPeerID(cs)
		if err != nil {
			return err
		}
		if !k.allowed(id) {
			return fmt.Errorf("peer identity %q is not enrolled", id)
		}
		return nil
	})
	return k, nil
}

// readKeyFile loads the shared HS256 key. The bytes are used as they are
// (cmd/devcert writes 32 random bytes); the contents are never logged.
func readKeyFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open JWT key file: %w", err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxKeyFile+1))
	if err != nil {
		return nil, fmt.Errorf("read JWT key file: %w", err)
	}
	if len(b) < security.MinKeyBytes || len(b) > maxKeyFile {
		return nil, fmt.Errorf("JWT key file must hold %d to %d bytes", security.MinKeyBytes, maxKeyFile)
	}
	return b, nil
}

// allowed: an enrolled identity other than this node.
func (k *secureKit) allowed(id string) bool { return id != k.id && k.allow[id] }

// peerToken issues the reader token this node presents to its peers. The
// subject is this node, so a receiver can bind it to the client certificate.
func (k *secureKit) peerToken() (string, error) {
	return k.validator.Issue(k.id, security.RoleReader, PeerTokenTTL)
}

func (k *secureKit) newClient(verify func(tls.ConnectionState) error) *http.Client {
	cfg := k.base.Clone()
	cfg.ServerName = "" // the transport uses the URL host
	cfg.VerifyConnection = verify
	return &http.Client{
		Timeout: k.timeout,
		Transport: &http.Transport{
			TLSClientConfig:       cfg,
			ForceAttemptHTTP2:     true,
			TLSHandshakeTimeout:   k.timeout,
			ResponseHeaderTimeout: k.timeout,
			MaxIdleConnsPerHost:   2,
			IdleConnTimeout:       30 * time.Second,
		},
		// A peer cannot redirect this node to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// clientFor returns the client that only completes a handshake with a server
// whose certificate identity is id, so a token is never sent to anyone else.
func (k *secureKit) clientFor(id string) *http.Client {
	k.mu.Lock()
	defer k.mu.Unlock()
	if c, ok := k.clients[id]; ok {
		return c
	}
	c := k.newClient(rpcfiles.ExpectPeer(id))
	k.clients[id] = c
	return c
}

func (k *secureKit) closeIdle() {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, c := range k.clients {
		c.CloseIdleConnections()
	}
	k.hello.CloseIdleConnections()
}

// tokenTransport adds this node's bearer token to each request. It wraps a
// transport that only completes a handshake with the expected identity, so
// the header is written only after that identity is proven.
type tokenTransport struct {
	base  http.RoundTripper
	token func() (string, error)
}

func (t tokenTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	tok, err := t.token()
	if err != nil {
		return nil, err
	}
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+tok)
	return t.base.RoundTrip(r)
}

// transferClient is the client given to transfer.Fetch for peer id: mutual
// TLS to that identity only, token attached, no client-wide timeout (Fetch
// derives its own deadline from the context).
func (k *secureKit) transferClient(id string) *http.Client {
	return &http.Client{Transport: tokenTransport{base: k.clientFor(id).Transport, token: k.peerToken}}
}

// peerRequest sends an authenticated request to the peer listener of id.
func (k *secureKit) peerRequest(ctx context.Context, id, method, rawURL string, body io.Reader) (*http.Response, error) {
	if !k.allowed(id) {
		return nil, fmt.Errorf("peer %q is not enrolled", id)
	}
	tok, err := k.peerToken()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return k.clientFor(id).Do(req)
}

// protectAPI puts the client API behind JWT roles. Only /healthz is public:
// it reports the node ID and readiness and nothing else. Reads (GET, HEAD)
// need reader; every other method needs writer.
func (k *secureKit) protectAPI(next http.Handler) http.Handler {
	reader := security.Require(k.validator, security.RoleReader, next)
	writer := security.Require(k.validator, security.RoleWriter, next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/healthz":
			next.ServeHTTP(w, r)
		case r.Method == http.MethodGet || r.Method == http.MethodHead:
			reader.ServeHTTP(w, r)
		default:
			writer.ServeHTTP(w, r)
		}
	})
}

type peerIDKey struct{}

// peerFrom returns the verified identity attached by the peer guards.
func peerFrom(ctx context.Context) string {
	id, _ := ctx.Value(peerIDKey{}).(string)
	return id
}

// enrolled admits a request on the peer listener only if the TLS handshake
// verified a client certificate (the listener requires one) whose identity
// is enrolled.
func (k *secureKit) enrolled(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil {
			httpapi.ErrorJSON(w, http.StatusUnauthorized, "client_certificate_required")
			return
		}
		id, err := security.VerifiedPeerID(*r.TLS)
		if err != nil {
			httpapi.ErrorJSON(w, http.StatusUnauthorized, "client_certificate_required")
			return
		}
		if !k.allowed(id) {
			httpapi.ErrorJSON(w, http.StatusForbidden, "peer_not_enrolled")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), peerIDKey{}, id)))
	})
}

// peerAuth is enrolled plus a reader token whose subject is the certificate
// identity: a certificate alone is not authorisation, and a token alone is
// not accepted on the peer listener.
func (k *secureKit) peerAuth(next http.Handler) http.Handler {
	bound := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, ok := security.ClaimsFromContext(r.Context())
		if !ok || claims.Subject != peerFrom(r.Context()) {
			httpapi.ErrorJSON(w, http.StatusForbidden, "token_subject_mismatch")
			return
		}
		next.ServeHTTP(w, r)
	})
	return k.enrolled(security.Require(k.validator, security.RoleReader, bound))
}

// helloResponse is what a node tells an enrolled peer about itself. It holds
// only advertised addresses.
type helloResponse struct {
	NodeID        string `json:"node_id"`
	GRPCAdvertise string `json:"grpc_advertise"`
	PeerURL       string `json:"peer_url"`
}

// peerMux builds the routes of the peer HTTPS listener.
func (k *secureKit) peerMux(c config.Config, files *fileService, hub *eventHub, cl *cluster) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { httpapi.ErrorJSON(w, http.StatusNotFound, "not_found") })
	// hello is answered before the caller has sent any token: the caller does
	// not yet know which identity it reached, and a bearer token must only go
	// to a known identity. It needs an enrolled certificate and reveals
	// nothing beyond the advertised addresses.
	mux.Handle("GET /v1/peer/hello", k.enrolled(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpapi.WriteJSON(w, http.StatusOK, helloResponse{NodeID: c.ID, GRPCAdvertise: c.GRPCAdvertise, PeerURL: c.PeerHTTPAdvertise})
	})))
	mux.Handle("POST /v1/peer/events", k.peerAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e events.Event
		if err := decodePeerJSON(w, r, &e); err != nil {
			httpapi.ErrorJSON(w, http.StatusBadRequest, "invalid_event")
			return
		}
		// The event's origin is bound to the sender's certificate: a peer
		// cannot inject events in another node's name.
		if e.Origin != peerFrom(r.Context()) {
			httpapi.ErrorJSON(w, http.StatusForbidden, "origin_mismatch")
			return
		}
		accepted := hub.inbound(e)
		if accepted && cl != nil {
			cl.enqueue(e.Origin) // event-triggered reconciliation
		}
		httpapi.WriteJSON(w, http.StatusAccepted, map[string]bool{"accepted": accepted})
	})))
	if files != nil {
		// Verified file transfer (used by Week 10 reconciliation). There is
		// no second, unprotected file server.
		download := k.peerAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			files.download(w, r, r.PathValue("name"))
		}))
		mux.Handle("GET /v1/peer/files/{name}", download)
		mux.Handle("HEAD /v1/peer/files/{name}", download)
	}
	if cl != nil {
		// Week 10: authenticated gossip and the versioned catalogue.
		mux.Handle("POST /v1/peer/announce", k.peerAuth(http.HandlerFunc(cl.handleAnnounce)))
		mux.Handle("GET /v1/peer/catalog", k.peerAuth(http.HandlerFunc(cl.handleCatalog)))
	}
	return mux
}

// decodePeerJSON reads exactly one bounded JSON object.
func decodePeerJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		return errors.New("content type")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxPeerBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data")
	}
	return nil
}

// notifyOverTLS is the secure Forward sender: each file.added event is
// posted to the peer listener of every registered, enrolled peer.
func (k *secureKit) notifyOverTLS(peers *state.Registry) func(context.Context, events.Event) error {
	return func(ctx context.Context, e events.Event) error {
		body, err := json.Marshal(e)
		if err != nil {
			return err
		}
		var errs []error
		for _, p := range peers.Snapshot() {
			if p.HTTPAddress == "" || p.Status == "offline" || !k.allowed(p.ID) {
				continue
			}
			resp, err := k.peerRequest(ctx, p.ID, http.MethodPost, "https://"+p.HTTPAddress+"/v1/peer/events", strings.NewReader(string(body)))
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", p.ID, err))
				continue
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxPeerBody))
			resp.Body.Close()
			if resp.StatusCode != http.StatusAccepted {
				errs = append(errs, fmt.Errorf("%s: status %d", p.ID, resp.StatusCode))
			}
		}
		return errors.Join(errs...)
	}
}

// helloPeer asks a seed who it is. The answer is trusted only as far as the
// certificate: the reported node ID must equal the verified identity.
func (k *secureKit) helloPeer(ctx context.Context, seed string) (helloResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(seed, "/")+"/v1/peer/hello", nil)
	if err != nil {
		return helloResponse{}, err
	}
	resp, err := k.hello.Do(req)
	if err != nil {
		return helloResponse{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return helloResponse{}, fmt.Errorf("hello status %d", resp.StatusCode)
	}
	if resp.TLS == nil {
		return helloResponse{}, errors.New("hello was not served over TLS")
	}
	id, err := security.VerifiedPeerID(*resp.TLS)
	if err != nil {
		return helloResponse{}, err
	}
	var h helloResponse
	dec := json.NewDecoder(io.LimitReader(resp.Body, maxPeerBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil {
		return helloResponse{}, fmt.Errorf("decode hello: %w", err)
	}
	if h.NodeID != id {
		return helloResponse{}, fmt.Errorf("hello node_id %q does not match certificate identity %q", h.NodeID, id)
	}
	return h, nil
}

// discoverPeerSeed is the secure form of discoverSeed (same retry policy).
func discoverPeerSeed(ctx context.Context, k *secureKit, seed string, peers *state.Registry, hub *eventHub, log *slog.Logger) {
	u, err := url.Parse(seed)
	if err != nil || u.Host == "" {
		log.Warn("invalid peer seed", "seed", seed)
		return
	}
	var lastErr error
	for attempt := 1; attempt <= SeedAttempts; attempt++ {
		h, err := k.helloPeer(ctx, seed)
		if err == nil {
			// The address actually reached (and verified) is recorded, not
			// the one the peer claims for itself.
			if err := peers.DiscoveredPeer(h.NodeID, h.GRPCAdvertise, u.Host); err != nil {
				log.Warn("seed not registered", "seed", seed, "error", err.Error())
				return
			}
			log.Info("seed registered over mutual TLS", "seed", seed, "peer", h.NodeID, "attempt", attempt)
			hub.publish(KindPeerDiscovered, h.NodeID)
			return
		}
		if ctx.Err() != nil {
			return
		}
		if lastErr == nil || attempt%10 == 0 {
			log.Info("seed not reachable yet; will retry", "seed", seed, "attempt", attempt, "error", err.Error())
		}
		lastErr = err
		t := time.NewTimer(SeedRetry)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
	log.Warn("seed gave up after the retry limit", "seed", seed, "attempts", SeedAttempts, "error", lastErr.Error())
}

// servePeer runs the peer HTTPS listener until ctx ends.
func servePeer(ctx context.Context, wg *sync.WaitGroup, addr string, cfg *tls.Config, h http.Handler, timeout time.Duration, log *slog.Logger) (io.Closer, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen on peer HTTPS %s: %w", addr, err)
	}
	srv := &http.Server{
		Handler: h, TLSConfig: cfg,
		ReadHeaderTimeout: timeout, ReadTimeout: 4 * timeout, WriteTimeout: 4 * timeout,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := srv.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Warn("peer HTTPS stopped", "error", err.Error())
		}
	}()
	return closerFunc(func() error {
		sctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := srv.Shutdown(sctx); err != nil {
			return srv.Close()
		}
		return nil
	}), nil
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }
