package app

// Week 8 tests: external configuration, deployment mode, seeds with bounded
// retry, persistence and isolation, using the real node (Run).

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/model"
)

func port(addr string) string { _, p, _ := net.SplitHostPort(addr); return p }

// deploymentArgs makes a node listen on every interface (deployment mode) and
// advertise 127.0.0.1, which stands in for its Compose service name.
func deploymentArgs(id, httpAddr, grpcAddr, data string, seeds ...string) []string {
	return []string{"-id=" + id, "-http=0.0.0.0:" + port(httpAddr), "-grpc=0.0.0.0:" + port(grpcAddr), "-data=" + data,
		"-http-advertise=http://127.0.0.1:" + port(httpAddr), "-grpc-advertise=127.0.0.1:" + port(grpcAddr),
		"-peer-seeds=" + strings.Join(seeds, ","), "-security-mode=insecure-lab"} // Week 9: cleartext deployment must be explicit
}

func peersOf(t *testing.T, base string) []model.Peer {
	t.Helper()
	resp, err := http.Get(base + "/v1/peers")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var ps []model.Peer
	json.NewDecoder(resp.Body).Decode(&ps)
	return ps
}

func healthID(t *testing.T, base string) string {
	t.Helper()
	resp, err := http.Get(base + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var h map[string]string
	json.NewDecoder(resp.Body).Decode(&h)
	return h["node_id"]
}

func TestWeek08_EnvironmentConfigurationAndPrecedence(t *testing.T) {
	env := map[string]string{"NODE_ID": "node-b", "HTTP_ADDR": "0.0.0.0:8080", "GRPC_ADDR": "0.0.0.0:9090",
		"HTTP_ADVERTISE": "http://node-b:8080", "GRPC_ADVERTISE": "node-b:9090", "DATA_DIR": t.TempDir(),
		"PEER_SEEDS": "node-c:9090, node-a:9090", "MAX_FILE_BYTES": "2048", "SECURITY_MODE": "insecure-lab"}
	c, err := config.ParseEnv(nil, io.Discard, func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if c.ID != "node-b" || c.HTTP != "0.0.0.0:8080" || c.MaxFileBytes != 2048 || len(c.PeerSeeds) != 2 || c.PeerSeeds[1] != "node-a:9090" || !c.Container() {
		t.Fatalf("environment not applied: %+v", c)
	}
	// An explicit flag wins over the environment.
	c, err = config.ParseEnv([]string{"-id=node-z"}, io.Discard, func(k string) string { return env[k] })
	if err != nil || c.ID != "node-z" {
		t.Fatalf("flag precedence: %v %v", c.ID, err)
	}
	// Without the environment the CW1 loopback default is unchanged.
	if c, err := config.ParseEnv(nil, io.Discard, func(string) string { return "" }); err != nil || c.Container() || c.HTTP != "127.0.0.1:8081" {
		t.Fatalf("local default changed: %+v %v", c, err)
	}
}

func TestWeek08_DeploymentRules(t *testing.T) {
	d := t.TempDir()
	base := map[string]string{"HTTP_ADDR": "0.0.0.0:8080", "GRPC_ADDR": "0.0.0.0:9090", "HTTP_ADVERTISE": "http://node-a:8080",
		"GRPC_ADVERTISE": "node-a:9090", "DATA_DIR": d, "SECURITY_MODE": "insecure-lab"}
	bad := map[string]map[string]string{
		"no data directory":            {"DATA_DIR": ""},
		"advertise 0.0.0.0":            {"HTTP_ADVERTISE": "http://0.0.0.0:8080"},
		"advertise missing":            {"GRPC_ADVERTISE": ""},
		"advertise with path":          {"HTTP_ADVERTISE": "http://node-a:8080/x"},
		"advertise wrong scheme":       {"HTTP_ADVERTISE": "ftp://node-a:8080"},
		"bad host name":                {"GRPC_ADVERTISE": "Node_A:9090"},
		"seed is not host:port":        {"PEER_SEEDS": "node-b"},
		"oversized limit":              {"MAX_FILE_BYTES": "999999999999"},
		"non-numeric limit":            {"MAX_FILE_BYTES": "ten"},
		"public listener without data": {"DATA_DIR": "", "GRPC_ADDR": ""},
		"cleartext not requested":      {"SECURITY_MODE": ""}, // Week 9
	}
	for name, change := range bad {
		env := map[string]string{}
		for k, v := range base {
			env[k] = v
		}
		for k, v := range change {
			env[k] = v
		}
		if _, err := config.ParseEnv(nil, io.Discard, func(k string) string { return env[k] }); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// CW1 sockets stay loopback-only even in deployment mode.
	if _, err := config.ParseEnv([]string{"-tcp=0.0.0.0:7000"}, io.Discard, func(k string) string { return base[k] }); err == nil {
		t.Error("non-loopback TCP accepted")
	}
	// In local mode a seed must be a loopback address.
	if _, err := config.ParseEnv([]string{"-peer-seeds=node-b:9090"}, io.Discard, func(string) string { return "" }); err == nil {
		t.Error("non-loopback seed accepted in local mode")
	}
}

// Three independently configured nodes. node-c starts last, so node-b's
// seed is unreachable at first and is registered only after retries. Each
// node reports its own identity and can reach its seed over gRPC.
func TestWeek08_ThreeNodesSeedsAndLateStart(t *testing.T) {
	type n struct{ id, http, grpc, data string }
	a := n{"node-a", freeAddr(t), freeAddr(t), t.TempDir()}
	b := n{"node-b", freeAddr(t), freeAddr(t), t.TempDir()}
	c := n{"node-c", freeAddr(t), freeAddr(t), t.TempDir()}
	seed := func(x n) string { return "127.0.0.1:" + port(x.grpc) }
	stopA := runNode(t, deploymentArgs(a.id, a.http, a.grpc, a.data, seed(b))...)
	defer stopA()
	stopB := runNode(t, deploymentArgs(b.id, b.http, b.grpc, b.data, seed(c))...) // node-c not up yet
	defer stopB()
	base := func(x n) string { return "http://127.0.0.1:" + port(x.http) }
	waitFor(t, "node-a registers node-b", func() bool { ps := peersOf(t, base(a)); return len(ps) == 1 && ps[0].ID == "node-b" })
	if len(peersOf(t, base(b))) != 0 {
		t.Fatal("node-b registered a seed that is not running")
	}
	stopC := runNode(t, deploymentArgs(c.id, c.http, c.grpc, c.data, seed(a))...)
	defer stopC()
	waitFor(t, "node-b registers node-c after retrying", func() bool { ps := peersOf(t, base(b)); return len(ps) == 1 && ps[0].ID == "node-c" })
	for _, x := range []n{a, b, c} {
		if got := healthID(t, base(x)); got != x.id {
			t.Fatalf("%s reports %q", x.id, got)
		}
	}
	// Real remote call by advertised address: node-a asks node-b over gRPC.
	resp, err := http.Get(base(a) + "/v1/remote-files?peer_id=node-b")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("remote-files: %v %v", err, resp)
	}
	resp.Body.Close()
}

// Data written to node-a survives a restart (Recover), is absent from
// node-b's independent storage, and a fresh data directory starts empty.
func TestWeek08_PersistenceAndIsolation(t *testing.T) {
	ah, ag, bh, bg := freeAddr(t), freeAddr(t), freeAddr(t), freeAddr(t)
	ad, bd := t.TempDir(), t.TempDir()
	stopB := runNode(t, deploymentArgs("node-b", bh, bg, bd)...)
	defer stopB()
	stopA := runNode(t, deploymentArgs("node-a", ah, ag, ad)...)
	a, b := "http://127.0.0.1:"+port(ah), "http://127.0.0.1:"+port(bh)
	body := []byte("persist me")
	if code, _ := upload(t, a, "keep.txt", body, hexSum(body)); code != 201 {
		t.Fatal("upload failed")
	}
	if len(catalogue(t, b)) != 0 {
		t.Fatal("file appeared on node-b without any transfer")
	}
	stopA()
	stopA = runNode(t, deploymentArgs("node-a", ah, ag, ad)...)
	list := catalogue(t, a)
	if len(list) != 1 || list[0].SHA256 != hexSum(body) {
		t.Fatalf("after restart: %v", list)
	}
	stopA()
	stopA = runNode(t, deploymentArgs("node-a", ah, ag, t.TempDir())...)
	defer stopA()
	if n := len(catalogue(t, a)); n != 0 {
		t.Fatalf("fresh data directory lists %d files", n)
	}
}
