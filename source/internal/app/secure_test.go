package app

// Week 9 tests: TLS, JWT roles and mutual TLS through the real node (Run).
// All key material is generated per test by internal/testpki; nothing is
// committed and no token is printed.

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "example.edu/6cc545/cw1/api/files/v1"
	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/events"
	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/rpcfiles"
	"example.edu/6cc545/cw1/internal/security"
	"example.edu/6cc545/cw1/internal/testpki"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// lab is one throw-away trust domain: a CA, node-a..node-c and a JWT key.
type lab struct {
	dir, ca, jwt string
	key          []byte
	pool         *x509.CertPool
}

func newLab(t *testing.T) *lab {
	t.Helper()
	dir := t.TempDir()
	ca := testpki.NewCA(t, "cw2-test-ca")
	var caFile string
	for _, id := range []string{"node-a", "node-b", "node-c"} {
		caFile, _, _ = ca.Issue(t, dir, id)
	}
	jwtFile, key := testpki.JWTKey(t, dir)
	pool := x509.NewCertPool()
	pool.AddCert(ca.Cert)
	return &lab{dir: dir, ca: caFile, jwt: jwtFile, key: key, pool: pool}
}

func (l *lab) cert(id string) (string, string) {
	return filepath.Join(l.dir, id+".crt"), filepath.Join(l.dir, id+".key")
}

func (l *lab) token(t *testing.T, sub, role string) string {
	t.Helper()
	tok, err := security.TokenValidator{Key: l.key, Issuer: "cw2-lab", Audience: "cw2-api"}.Issue(sub, role, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// node addresses of one secure test node.
type secNode struct {
	id, http, grpc, peer, data string
}

func newSecNode(t *testing.T, id string) secNode {
	return secNode{id: id, http: freeAddr(t), grpc: freeAddr(t), peer: freeAddr(t), data: t.TempDir()}
}

func (n secNode) base() string { return "https://" + n.http }

func (l *lab) args(n secNode, allow string, seeds ...string) []string {
	crt, key := l.cert(n.id)
	return []string{"-id=" + n.id, "-http=" + n.http, "-grpc=" + n.grpc, "-peer-http=" + n.peer, "-data=" + n.data,
		"-http-advertise=https://" + n.http, "-grpc-advertise=" + n.grpc, "-peer-http-advertise=https://" + n.peer,
		"-security-mode=required", "-tls-cert=" + crt, "-tls-key=" + key, "-ca=" + l.ca, "-jwt-key=" + l.jwt,
		"-peer-allowlist=" + allow, "-peer-seeds=" + strings.Join(seeds, ",")}
}

// apiClient trusts the lab CA and presents no client certificate, like a
// user of the client API.
func (l *lab) apiClient() *http.Client {
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: l.pool, MinVersion: tls.VersionTLS13}}}
}

// peerClient presents the certificate of id (or none when id is "").
func (l *lab) peerClient(t *testing.T, id string, roots *x509.CertPool) *http.Client {
	t.Helper()
	cfg := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}
	if id != "" {
		crt, key := l.cert(id)
		pair, err := tls.LoadX509KeyPair(crt, key)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Certificates = []tls.Certificate{pair}
	}
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: cfg}}
}

// runSecure starts a node and waits for its HTTPS /healthz.
func (l *lab) runSecure(t *testing.T, args []string) func() {
	t.Helper()
	c, err := config.Parse(args, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c) }()
	client := l.apiClient()
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get("https://" + c.HTTP + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		select {
		case err := <-done:
			cancel()
			t.Fatalf("node %s exited during startup: %v", c.ID, err)
		default:
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("node %s did not become healthy: %v", c.ID, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("%s stopped with %v", c.ID, err)
			}
		case <-time.After(8 * time.Second):
			t.Errorf("%s did not stop within 8s", c.ID)
		}
	}
}

func call(t *testing.T, c *http.Client, method, url, token string, body []byte, hdr map[string]string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body == nil {
		req.Body = nil
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	return resp.StatusCode, resp.Header, b
}

func putFile(t *testing.T, c *http.Client, base, token, name string, data []byte) int {
	t.Helper()
	code, _, _ := call(t, c, http.MethodPut, base+"/v1/files/"+name, token, data, map[string]string{"X-Content-SHA256": hexSum(data)})
	return code
}

func TestWeek09_ClientAPIRequiresTLSAndRoles(t *testing.T) {
	l := newLab(t)
	a := newSecNode(t, "node-a")
	defer l.runSecure(t, l.args(a, "node-b"))()
	c := l.apiClient()

	// Plaintext to the HTTPS port is refused; there is no cleartext path.
	if resp, err := http.Get("http://" + a.http + "/healthz"); err == nil {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(b), "HTTPS") {
			t.Fatalf("plaintext request: got %d %q", resp.StatusCode, b)
		}
	}
	// A client that does not trust the lab CA cannot connect.
	if _, err := (&http.Client{Timeout: 2 * time.Second}).Get(a.base() + "/healthz"); err == nil {
		t.Fatal("connection without the lab CA succeeded")
	}
	// Only /healthz is public.
	if code, _, _ := call(t, c, http.MethodGet, a.base()+"/healthz", "", nil, nil); code != http.StatusOK {
		t.Fatalf("healthz: %d", code)
	}

	expired, _ := security.TokenValidator{Key: l.key, Issuer: "cw2-lab", Audience: "cw2-api",
		Now: func() time.Time { return time.Now().Add(-time.Hour) }}.Issue("student", "reader", time.Minute)
	otherKey := bytes.Repeat([]byte{7}, 32)
	forged, _ := security.TokenValidator{Key: otherKey, Issuer: "cw2-lab", Audience: "cw2-api"}.Issue("student", "writer", time.Minute)
	wrongAud, _ := security.TokenValidator{Key: l.key, Issuer: "cw2-lab", Audience: "other"}.Issue("student", "writer", time.Minute)
	for name, hdr := range map[string]string{
		"missing":   "",
		"basic":     "Basic dXNlcjpwYXNz",
		"empty":     "Bearer ",
		"expired":   "Bearer " + expired,
		"signature": "Bearer " + forged,
		"audience":  "Bearer " + wrongAud,
		"garbage":   "Bearer not.a.jwt",
	} {
		h := map[string]string{}
		if hdr != "" {
			h["Authorization"] = hdr
		}
		code, header, _ := call(t, c, http.MethodGet, a.base()+"/v1/files", "", nil, h)
		if code != http.StatusUnauthorized || !strings.HasPrefix(header.Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("%s token: got %d (WWW-Authenticate %q), want 401", name, code, header.Get("WWW-Authenticate"))
		}
	}

	reader, writer := l.token(t, "student", "reader"), l.token(t, "student", "writer")
	data := []byte("week nine")
	if code := putFile(t, c, a.base(), reader, "w9.txt", data); code != http.StatusForbidden {
		t.Fatalf("reader PUT: %d, want 403", code)
	}
	if code, _, body := call(t, c, http.MethodGet, a.base()+"/v1/files", reader, nil, nil); code != http.StatusOK || strings.Contains(string(body), "w9.txt") {
		t.Fatalf("rejected write changed state: %d %s", code, body)
	}
	if entries, _ := os.ReadDir(filepath.Join(a.data, "files")); len(entries) != 0 {
		t.Fatalf("rejected write left %d entries on disk", len(entries))
	}
	if code := putFile(t, c, a.base(), writer, "w9.txt", data); code != http.StatusCreated {
		t.Fatalf("writer PUT: %d, want 201", code)
	}
	if code, _, body := call(t, c, http.MethodGet, a.base()+"/v1/files/w9.txt", reader, nil, nil); code != http.StatusOK || string(body) != string(data) {
		t.Fatalf("reader GET: %d %q", code, body)
	}
}

func TestWeek09_PeersUseMutualTLSAndBoundIdentity(t *testing.T) {
	l := newLab(t)
	a, b := newSecNode(t, "node-a"), newSecNode(t, "node-b")
	defer l.runSecure(t, l.args(a, "node-b"))()
	defer l.runSecure(t, l.args(b, "node-a", "https://"+a.peer))()
	c := l.apiClient()
	reader, writer := l.token(t, "student", "reader"), l.token(t, "student", "writer")

	// b discovers a over mutual TLS; the ID comes from a's certificate.
	waitFor(t, "node-b registers node-a", func() bool {
		_, _, body := call(t, c, http.MethodGet, b.base()+"/v1/peers", reader, nil, nil)
		var ps []model.Peer
		_ = json.Unmarshal(body, &ps)
		return len(ps) == 1 && ps[0].ID == "node-a" && ps[0].GRPCAddress == a.grpc
	})

	// gRPC over mutual TLS: b lists a's catalogue.
	if code := putFile(t, c, a.base(), writer, "a.txt", []byte("from a")); code != http.StatusCreated {
		t.Fatalf("PUT on a: %d", code)
	}
	code, _, body := call(t, c, http.MethodGet, b.base()+"/v1/remote-files?peer_id=node-a", reader, nil, nil)
	if code != http.StatusOK || !strings.Contains(string(body), `"node_id":"node-a"`) || !strings.Contains(string(body), "a.txt") {
		t.Fatalf("remote-files over mTLS: %d %s", code, body)
	}

	// Event forwarding over mutual TLS: b's file.added reaches a.
	if code := putFile(t, c, b.base(), writer, "b.txt", []byte("from b")); code != http.StatusCreated {
		t.Fatalf("PUT on b: %d", code)
	}
	waitFor(t, "node-a receives node-b's event", func() bool {
		_, _, body := call(t, c, http.MethodGet, a.base()+"/v1/events?kind="+KindPeerFileAdded, reader, nil, nil)
		return strings.Contains(string(body), `"Origin":"node-b"`) && strings.Contains(string(body), `"Name":"b.txt"`)
	})

	peerURL := "https://" + a.peer
	// No client certificate: the handshake fails.
	if _, err := l.peerClient(t, "", l.pool).Get(peerURL + "/v1/peer/hello"); err == nil {
		t.Fatal("peer listener accepted a client without a certificate")
	}
	// Certificate from an untrusted CA: the handshake fails.
	rogue := testpki.NewCA(t, "rogue")
	rdir := t.TempDir()
	_, rcrt, rkey := rogue.Issue(t, rdir, "node-b")
	pair, _ := tls.LoadX509KeyPair(rcrt, rkey)
	rc := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: l.pool, Certificates: []tls.Certificate{pair}}}}
	if _, err := rc.Get(peerURL + "/v1/peer/hello"); err == nil {
		t.Fatal("peer listener accepted a certificate from an untrusted CA")
	}
	// Trusted certificate, identity not enrolled at node-a: 403.
	if code, _, _ := call(t, l.peerClient(t, "node-c", l.pool), http.MethodGet, peerURL+"/v1/peer/hello", "", nil, nil); code != http.StatusForbidden {
		t.Fatalf("non-enrolled node-c: %d, want 403", code)
	}
	// Enrolled certificate but no token: 401. Certificate alone is not
	// authorisation.
	pbc := l.peerClient(t, "node-b", l.pool)
	ev, _ := json.Marshal(events.Event{ID: "x1", Kind: KindFileAdded, Origin: "node-b", Name: "f"})
	jsonHdr := map[string]string{"Content-Type": "application/json"}
	if code, _, _ := call(t, pbc, http.MethodPost, peerURL+"/v1/peer/events", "", ev, jsonHdr); code != http.StatusUnauthorized {
		t.Fatalf("peer event without token: %d, want 401", code)
	}
	// Token subject differs from the certificate identity: 403.
	if code, _, _ := call(t, pbc, http.MethodPost, peerURL+"/v1/peer/events", l.token(t, "node-c", "reader"), ev, jsonHdr); code != http.StatusForbidden {
		t.Fatalf("token for another subject: %d, want 403", code)
	}
	// Event claiming another origin: 403.
	spoof, _ := json.Marshal(events.Event{ID: "x2", Kind: KindFileAdded, Origin: "node-c", Name: "f"})
	if code, _, _ := call(t, pbc, http.MethodPost, peerURL+"/v1/peer/events", l.token(t, "node-b", "reader"), spoof, jsonHdr); code != http.StatusForbidden {
		t.Fatalf("spoofed origin: %d, want 403", code)
	}
	// Verified file transfer: certificate + bound token.
	code, h, got := call(t, pbc, http.MethodGet, peerURL+"/v1/peer/files/a.txt", l.token(t, "node-b", "reader"), nil, nil)
	if code != http.StatusOK || string(got) != "from a" || h.Get("X-Content-SHA256") != hexSum([]byte("from a")) {
		t.Fatalf("peer file transfer: %d %q", code, got)
	}
	// The client API never serves peer routes.
	if code, _, _ := call(t, c, http.MethodGet, a.base()+"/v1/peer/files/a.txt", reader, nil, nil); code != http.StatusNotFound {
		t.Fatalf("peer route on the client API: %d, want 404", code)
	}
}

func TestWeek09_GRPCRejectsUnauthenticatedCallers(t *testing.T) {
	l := newLab(t)
	a := newSecNode(t, "node-a")
	defer l.runSecure(t, l.args(a, "node-b,node-c"))()

	list := func(creds credentials.TransportCredentials, token, requester string) error {
		conn, err := grpc.NewClient(a.grpc, grpc.WithTransportCredentials(creds))
		if err != nil {
			return err
		}
		defer conn.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if token != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
		}
		_, err = pb.NewFileServiceClient(conn).ListFiles(ctx, &pb.ListFilesRequest{RequesterId: requester})
		return err
	}
	mtls := func(id string) credentials.TransportCredentials {
		crt, key := l.cert(id)
		cfg, err := security.ClientTLS(crt, key, l.ca, "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		return credentials.NewTLS(cfg)
	}
	wantCode := func(name string, err error, want codes.Code) {
		t.Helper()
		if status.Code(err) != want {
			t.Errorf("%s: got %v, want %s", name, err, want)
		}
	}
	if err := list(insecure.NewCredentials(), "", "node-b"); err == nil {
		t.Error("plaintext gRPC succeeded")
	}
	wantCode("no token", list(mtls("node-b"), "", "node-b"), codes.Unauthenticated)
	wantCode("token subject mismatch", list(mtls("node-b"), l.token(t, "node-c", "reader"), "node-b"), codes.PermissionDenied)
	wantCode("requester_id mismatch", list(mtls("node-b"), l.token(t, "node-b", "reader"), "node-c"), codes.PermissionDenied)
	wantCode("own identity", list(mtls("node-a"), l.token(t, "node-a", "reader"), "node-a"), codes.PermissionDenied)
	wantCode("allowed", list(mtls("node-b"), l.token(t, "node-b", "reader"), "node-b"), codes.OK)

	// The secure client refuses a server whose certificate is not the peer
	// it meant to reach (here node-a answers for "node-b").
	crt, key := l.cert("node-c")
	base, _ := security.ClientTLS(crt, key, l.ca, "peer")
	sc := &rpcfiles.SecureClient{Base: base, Allow: func(string) bool { return true },
		Token: func() (string, error) { return l.token(t, "node-c", "reader"), nil }}
	if _, err := sc.Fetch(context.Background(), a.grpc, "node-b", "node-c", 2*time.Second); err == nil {
		t.Error("secure client accepted the wrong server identity")
	}
	if resp, err := sc.Fetch(context.Background(), a.grpc, "node-a", "node-c", 2*time.Second); err != nil || resp.GetNodeId() != "node-a" {
		t.Errorf("secure client to the right identity: %v", err)
	}
}

func TestWeek09_StartupFailsOnIncompleteSecurity(t *testing.T) {
	l := newLab(t)
	short := filepath.Join(t.TempDir(), "short.key")
	if err := os.WriteFile(short, []byte("too-short"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(args []string) []string{
		"certificate for another node": func(a []string) []string {
			crt, key := l.cert("node-b")
			return append(a, "-tls-cert="+crt, "-tls-key="+key)
		},
		"missing JWT key":   func(a []string) []string { return append(a, "-jwt-key="+filepath.Join(l.dir, "absent.key")) },
		"short JWT key":     func(a []string) []string { return append(a, "-jwt-key="+short) },
		"missing CA":        func(a []string) []string { return append(a, "-ca="+filepath.Join(l.dir, "absent.pem")) },
		"key/cert mismatch": func(a []string) []string { _, key := l.cert("node-c"); return append(a, "-tls-key="+key) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			n := newSecNode(t, "node-a")
			c, err := config.Parse(mutate(l.args(n, "node-b")), io.Discard)
			if err != nil {
				t.Fatalf("config: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := Run(ctx, c); err == nil || errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Run: %v, want a startup error", err)
			}
		})
	}
	// Config-level refusals.
	n := newSecNode(t, "node-a")
	for name, extra := range map[string][]string{
		"empty CA":             {"-ca="},
		"http advertise":       {"-http-advertise=http://" + n.http},
		"no allow-list":        {"-peer-allowlist="},
		"plain seed":           {"-peer-seeds=" + n.grpc},
		"cleartext TCP notify": {"-notify=127.0.0.1:9"},
	} {
		if _, err := config.Parse(append(l.args(n, "node-b"), extra...), io.Discard); err == nil {
			t.Errorf("%s: configuration accepted", name)
		}
	}
}
