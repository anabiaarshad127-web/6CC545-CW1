package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

type diagView struct {
	NodeID string `json:"node_id"`
	Peers  struct {
		Known     int        `json:"known"`
		Available int        `json:"available"`
		List      []diagPeer `json:"list"`
	} `json:"peers"`
	Files struct {
		Stored int   `json:"stored"`
		Bytes  int64 `json:"bytes"`
	} `json:"files"`
	Events     map[string]uint64 `json:"events"`
	Membership map[string]uint64 `json:"membership"`
	Transfers  map[string]uint64 `json:"transfers"`
}

func diagOf(t *testing.T, l *lab, n secNode) diagView {
	t.Helper()
	code, _, body := call(t, l.apiClient(), http.MethodGet, n.base()+"/v1/diagnostics", l.token(t, "student", "reader"), nil, nil)
	if code != http.StatusOK {
		t.Fatalf("diagnostics on %s: %d %s", n.id, code, body)
	}
	var v diagView
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// The diagnostic snapshot reports peers and their availability, stored files,
// published and dropped events and transfer outcomes, needs the reader role,
// is read-only and leaks no credentials.
func TestFinal_DiagnosticSnapshot(t *testing.T) {
	l := newLab(t)
	a, b := newSecNode(t, "node-a"), newSecNode(t, "node-b")
	stopA := l.runSecure(t, l.clusterArgs(a))
	defer l.runSecure(t, l.clusterArgs(b, "https://"+a.peer))()
	waitFor(t, "membership", func() bool { return memberIDs(members(t, l, b)) == "node-a" })

	data := []byte("diagnostics test file\n")
	if code := putFile(t, l.apiClient(), a.base(), l.token(t, "student", "writer"), "d.txt", data); code != http.StatusCreated {
		t.Fatalf("PUT: %d", code)
	}
	waitFor(t, "node-b receives d.txt and catalogue updates", func() bool {
		code, got := content(t, l, b, "d.txt")
		if code != 200 || got != string(data) {
			return false
		}
		v := diagOf(t, l, b)
		return v.Files.Stored == 1 && v.Files.Bytes == int64(len(data))
	})

	v := diagOf(t, l, b)
	if v.NodeID != "node-b" || v.Peers.Known != 1 || v.Peers.Available != 1 || len(v.Peers.List) != 1 || v.Peers.List[0].ID != "node-a" || !v.Peers.List[0].Available {
		t.Fatalf("peers: %+v", v.Peers)
	}
	if v.Files.Stored != 1 || v.Files.Bytes != int64(len(data)) {
		t.Fatalf("files: %+v", v.Files)
	}
	if v.Events["published"] == 0 || v.Events["dropped"] != 0 {
		t.Fatalf("events: %v", v.Events)
	}
	if v.Transfers["fetched"] < 1 || v.Transfers["failed"] != 0 || v.Transfers["quarantined"] != 0 {
		t.Fatalf("transfers: %v", v.Transfers)
	}

	// Reader role required; read-only; no credential material in the body.
	if code, _, _ := call(t, l.apiClient(), http.MethodGet, b.base()+"/v1/diagnostics", "", nil, nil); code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", code)
	}
	if code, _, _ := call(t, l.apiClient(), http.MethodPost, b.base()+"/v1/diagnostics", l.token(t, "student", "writer"), []byte("{}"), nil); code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", code)
	}
	_, _, body := call(t, l.apiClient(), http.MethodGet, b.base()+"/v1/diagnostics", l.token(t, "student", "reader"), nil, nil)
	for _, s := range []string{"eyJ", "Bearer", "PRIVATE KEY"} {
		if strings.Contains(string(body), s) {
			t.Fatalf("diagnostics contain %q", s)
		}
	}

	// A stopped peer is reported as expired and no longer available.
	stopA()
	waitFor(t, "node-a expires in the snapshot", func() bool {
		d := diagOf(t, l, b)
		return d.Peers.Available == 0 && d.Membership["expired"] >= 1
	})
}
