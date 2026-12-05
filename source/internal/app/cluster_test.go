package app

// Week 10 node tests: membership, gossip, replay, verified transfer, conflict
// ordering, failure and recovery. Real nodes use short timings (heartbeat
// 100 ms, TTL 500 ms, anti-entropy 300 ms) instead of long sleeps.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/membership"
	"example.edu/6cc545/cw1/internal/state"
	"example.edu/6cc545/cw1/internal/storage"
	"example.edu/6cc545/cw1/internal/syncstate"
	"example.edu/6cc545/cw1/internal/transfer"
)

var fast = []string{"-heartbeat=100ms", "-member-ttl=500ms", "-sync-interval=300ms"}

func (l *lab) clusterArgs(n secNode, seeds ...string) []string {
	return append(l.args(n, "node-a,node-b,node-c", seeds...), fast...)
}

type memView struct {
	Incarnation uint64 `json:"incarnation"`
	Members     []struct {
		ID          string `json:"id"`
		Incarnation uint64 `json:"incarnation"`
	} `json:"members"`
	Stats map[string]uint64 `json:"stats"`
}

func members(t *testing.T, l *lab, n secNode) memView {
	t.Helper()
	_, _, body := call(t, l.apiClient(), http.MethodGet, n.base()+"/v1/membership", l.token(t, "student", "reader"), nil, nil)
	var v memView
	_ = json.Unmarshal(body, &v)
	return v
}

func memberIDs(v memView) string {
	var ids []string
	for _, m := range v.Members {
		ids = append(ids, m.ID)
	}
	return strings.Join(ids, ",")
}

type syncView struct {
	Clock      uint64                `json:"clock"`
	Files      []syncstate.Versioned `json:"files"`
	Quarantine []quarantined         `json:"quarantine"`
	Stats      map[string]uint64     `json:"stats"`
}

func syncOf(t *testing.T, l *lab, n secNode) syncView {
	t.Helper()
	_, _, body := call(t, l.apiClient(), http.MethodGet, n.base()+"/v1/sync", l.token(t, "student", "reader"), nil, nil)
	var v syncView
	_ = json.Unmarshal(body, &v)
	return v
}

func versionOf(v syncView, name string) (syncstate.Versioned, bool) {
	for _, f := range v.Files {
		if f.Name == name {
			return f, true
		}
	}
	return syncstate.Versioned{}, false
}

func content(t *testing.T, l *lab, n secNode, name string) (int, string) {
	t.Helper()
	code, _, body := call(t, l.apiClient(), http.MethodGet, n.base()+"/v1/files/"+name, l.token(t, "student", "reader"), nil, nil)
	return code, string(body)
}

func TestWeek10_ThreeNodesMembershipTransferAndSeedLoss(t *testing.T) {
	l := newLab(t)
	a, b, c := newSecNode(t, "node-a"), newSecNode(t, "node-b"), newSecNode(t, "node-c")
	stopA := l.runSecure(t, l.clusterArgs(a))
	defer l.runSecure(t, l.clusterArgs(b, "https://"+a.peer))()
	defer l.runSecure(t, l.clusterArgs(c, "https://"+a.peer))()
	writer := l.token(t, "student", "writer")

	// Every node learns the other two. b and c only had a as seed: they
	// meet through gossip candidates and then direct announcements.
	waitFor(t, "full membership", func() bool {
		return memberIDs(members(t, l, a)) == "node-b,node-c" && memberIDs(members(t, l, b)) == "node-a,node-c" && memberIDs(members(t, l, c)) == "node-a,node-b"
	})

	// A file written on a reaches b and c with the same bytes and digest.
	data := []byte("week ten from node-a\n")
	if code := putFile(t, l.apiClient(), a.base(), writer, "w10.txt", data); code != http.StatusCreated {
		t.Fatalf("PUT: %d", code)
	}
	for _, n := range []secNode{b, c} {
		waitFor(t, n.id+" receives w10.txt and its version record", func() bool {
			code, got := content(t, l, n, "w10.txt")
			if code != http.StatusOK || got != string(data) {
				return false
			}
			v, ok := versionOf(syncOf(t, l, n), "w10.txt")
			return ok && v.WriterID == "node-a" && v.Version == 1 && v.SHA256 == hexSum(data)
		})
	}

	// Stop the original seed. b and c keep exchanging data.
	stopA()
	waitFor(t, "node-a expires at b and c", func() bool {
		return memberIDs(members(t, l, b)) == "node-c" && memberIDs(members(t, l, c)) == "node-b"
	})
	second := []byte("written on node-b while the seed is down\n")
	if code := putFile(t, l.apiClient(), b.base(), writer, "after.txt", second); code != http.StatusCreated {
		t.Fatalf("PUT on b: %d", code)
	}
	waitFor(t, "node-c receives after.txt without the seed", func() bool { code, got := content(t, l, c, "after.txt"); return code == 200 && got == string(second) })

	// Restart a with the same data folder: a new incarnation, accepted by
	// the others, and anti-entropy brings it the file it missed.
	defer l.runSecure(t, l.clusterArgs(a))()
	if inc := members(t, l, a).Incarnation; inc != 2 {
		t.Fatalf("restarted incarnation %d, want 2", inc)
	}
	waitFor(t, "node-a rejoins with incarnation 2", func() bool {
		for _, m := range members(t, l, b).Members {
			if m.ID == "node-a" && m.Incarnation == 2 {
				return true
			}
		}
		return false
	})
	waitFor(t, "node-a catches up", func() bool { code, got := content(t, l, a, "after.txt"); return code == 200 && got == string(second) })

	// Stable: further anti-entropy rounds fetch nothing new.
	before := syncOf(t, l, c).Stats["fetched"]
	time.Sleep(time.Second)
	if after := syncOf(t, l, c).Stats["fetched"]; after != before {
		t.Fatalf("identical metadata caused new transfers: %d -> %d", before, after)
	}
}

func TestWeek10_ConflictingWritersConvergeDeterministically(t *testing.T) {
	l := newLab(t)
	a, b := newSecNode(t, "node-a"), newSecNode(t, "node-b")
	writer := l.token(t, "student", "writer")
	// Phase 1: two isolated nodes write the same name (version 1 each).
	stopA := l.runSecure(t, l.clusterArgs(a))
	stopB := l.runSecure(t, l.clusterArgs(b))
	fromA, fromB := []byte("version from a\n"), []byte("version from b!\n")
	putFile(t, l.apiClient(), a.base(), writer, "same.txt", fromA)
	putFile(t, l.apiClient(), b.base(), writer, "same.txt", fromB)
	stopA()
	stopB()
	// Phase 2: connect them. Equal versions: the larger writer ID (node-b)
	// wins on both nodes, whichever side compares.
	defer l.runSecure(t, l.clusterArgs(a, "https://"+b.peer))()
	defer l.runSecure(t, l.clusterArgs(b))()
	waitFor(t, "node-a adopts node-b's version and metadata", func() bool {
		code, got := content(t, l, a, "same.txt")
		if code != http.StatusOK || got != string(fromB) {
			return false
		}
		v, ok := versionOf(syncOf(t, l, a), "same.txt")
		return ok && v.Version == 1 && v.WriterID == "node-b" && v.SHA256 == hexSum(fromB)
	})
	for _, n := range []secNode{a, b} {
		v, _ := versionOf(syncOf(t, l, n), "same.txt")
		if v.Version != 1 || v.WriterID != "node-b" || v.SHA256 != hexSum(fromB) {
			t.Fatalf("%s: %+v", n.id, v)
		}
	}
	time.Sleep(700 * time.Millisecond)
	if _, got := content(t, l, b, "same.txt"); got != string(fromB) {
		t.Fatal("node-b changed its winner")
	}
	// A later write on a is version 2 (above everything a observed) and
	// wins everywhere.
	newer := []byte("newer write on a\n")
	putFile(t, l.apiClient(), a.base(), writer, "same.txt", newer)
	waitFor(t, "node-b adopts version 2 and metadata", func() bool {
		code, got := content(t, l, b, "same.txt")
		if code != http.StatusOK || got != string(newer) {
			return false
		}
		v, ok := versionOf(syncOf(t, l, b), "same.txt")
		return ok && v.Version == 2 && v.WriterID == "node-a" && v.SHA256 == hexSum(newer)
	})
	if v, _ := versionOf(syncOf(t, l, b), "same.txt"); v.Version != 2 || v.WriterID != "node-a" {
		t.Fatalf("version 2 record: %+v", v)
	}
}

// announce posts one announcement to n's peer listener as node-b.
func announce(t *testing.T, l *lab, n secNode, body []byte) (int, string) {
	t.Helper()
	code, _, resp := call(t, l.peerClient(t, "node-b", l.pool), http.MethodPost, "https://"+n.peer+"/v1/peer/announce",
		l.token(t, "node-b", "reader"), body, map[string]string{"Content-Type": "application/json"})
	return code, string(resp)
}

func gossipBody(id string, inc, seq uint64, cands int) []byte {
	g := gossip{Announcement: membership.Announcement{ID: id, Address: "https://127.0.0.1:1", Incarnation: inc, Sequence: seq}, Candidates: []candidate{}}
	for i := 0; i < cands; i++ {
		g.Candidates = append(g.Candidates, candidate{ID: "node-c", Address: "https://127.0.0.1:2"})
	}
	b, _ := json.Marshal(g)
	return b
}

func TestWeek10_AnnouncementReplayIdentityBoundsAndRestart(t *testing.T) {
	l := newLab(t)
	a := newSecNode(t, "node-a")
	stop := l.runSecure(t, l.clusterArgs(a))

	if code, body := announce(t, l, a, gossipBody("node-b", 1, 5, 0)); code != http.StatusOK {
		t.Fatalf("fresh announcement: %d %s", code, body)
	}
	for name, body := range map[string][]byte{"same": gossipBody("node-b", 1, 5, 0), "older": gossipBody("node-b", 1, 4, 0)} {
		if code, _ := announce(t, l, a, body); code != http.StatusConflict {
			t.Errorf("%s announcement: %d, want 409", name, code)
		}
	}
	if code, _ := announce(t, l, a, gossipBody("node-c", 9, 9, 0)); code != http.StatusForbidden {
		t.Errorf("announcement for another identity: %d, want 403", code)
	}
	if code, _ := announce(t, l, a, gossipBody("node-b", 1, 6, maxCandidates+1)); code != http.StatusBadRequest {
		t.Errorf("33 candidates: %d, want 400", code)
	}
	huge := append(bytes.Repeat([]byte(" "), maxGossipBody), gossipBody("node-b", 1, 7, 0)...)
	if code, _ := announce(t, l, a, huge); code != http.StatusBadRequest {
		t.Errorf("oversized body: %d, want 400", code)
	}
	// Replays do not refresh liveness: keep replaying past the TTL.
	deadline := time.Now().Add(900 * time.Millisecond)
	for time.Now().Before(deadline) {
		announce(t, l, a, gossipBody("node-b", 1, 5, 0))
		time.Sleep(50 * time.Millisecond)
	}
	if ids := memberIDs(members(t, l, a)); ids != "" {
		t.Fatalf("replayed announcements kept node-b live: %q", ids)
	}
	// Rejected input did not poison the watermark: the next real one works.
	if code, _ := announce(t, l, a, gossipBody("node-b", 1, 6, 0)); code != http.StatusOK {
		t.Fatalf("next sequence: %d", code)
	}
	stop()

	// Watermarks survive a restart.
	defer l.runSecure(t, l.clusterArgs(a))()
	if code, _ := announce(t, l, a, gossipBody("node-b", 1, 6, 0)); code != http.StatusConflict {
		t.Fatalf("replay after restart: %d, want 409", code)
	}
	if code, _ := announce(t, l, a, gossipBody("node-b", 2, 1, 0)); code != http.StatusOK {
		t.Fatalf("new incarnation after restart: %d, want 200", code)
	}
	if ids := memberIDs(members(t, l, a)); ids != "node-b" {
		t.Fatalf("members after restart: %q", ids)
	}
}

func TestWeek10_StateFailsClosed(t *testing.T) {
	l := newLab(t)
	cases := map[string]func(dir string){
		"corrupt node.json": func(d string) { os.WriteFile(filepath.Join(d, "node.json"), []byte("{not json"), 0o600) },
		"another node": func(d string) {
			os.WriteFile(filepath.Join(d, "node.json"), []byte(`{"node_id":"node-z","incarnation":3}`), 0o600)
		},
		"missing node.json": func(d string) {
			os.Remove(filepath.Join(d, "node.json"))
		},
		"corrupt watermarks": func(d string) { os.WriteFile(filepath.Join(d, "watermarks.json"), []byte(`{"node-b":[0,0]}`), 0o600) },
		"corrupt versions":   func(d string) { os.WriteFile(filepath.Join(d, "versions.json"), []byte(`[]`), 0o600) },
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			n := newSecNode(t, "node-a")
			l.runSecure(t, l.clusterArgs(n))() // creates valid state
			damage(stateDir(n.data))
			c, err := config.Parse(l.clusterArgs(n), io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := Run(ctx, c); err == nil || errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Run: %v, want a startup error", err)
			}
		})
	}
}

func nopLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// ---- version/commit coordination (no network peers) -------------------------

type bookFixture struct {
	files *fileService
	book  *versionBook
	dir   string
}

func newBookFixture(t *testing.T) *bookFixture {
	t.Helper()
	dir := t.TempDir()
	hub, err := newEventHub("node-a", 8, nopLogger())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hub.close)
	fs, err := newFileService(dir, 1024, state.NewCatalog(), hub)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := advanceIncarnation(dir, "node-a"); err != nil {
		t.Fatal(err)
	}
	b, err := loadVersionBook(dir, "node-a", nil)
	if err != nil {
		t.Fatal(err)
	}
	fs.book = b
	return &bookFixture{files: fs, book: b, dir: dir}
}

func (f *bookFixture) local(t *testing.T, name string, data []byte) syncstate.Versioned {
	t.Helper()
	v, err := f.book.localCommit(context.Background(), name, func() (storage.Metadata, error) {
		return f.files.store.Put(context.Background(), name, bytes.NewReader(data), int64(len(data)), hexSum(data))
	})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (f *bookFixture) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, "files", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (f *bookFixture) noTemp(t *testing.T) {
	t.Helper()
	if m, _ := filepath.Glob(filepath.Join(f.dir, "files", storage.TempPrefix+"*")); len(m) != 0 {
		t.Fatalf("temporary files left: %v", m)
	}
}

func proposal(name string, data []byte, version uint64, writer string) syncstate.Versioned {
	return syncstate.Versioned{Metadata: storage.Metadata{Name: name, Size: int64(len(data)), SHA256: hexSum(data)}, Version: version, WriterID: writer}
}

// fetchFrom builds the fetch step used by the node, against a TLS test server.
func fetchFrom(srv *httptest.Server, f *bookFixture, v syncstate.Versioned) func(context.Context) (storage.Metadata, error) {
	u, _ := url.Parse(srv.URL)
	return func(ctx context.Context) (storage.Metadata, error) {
		return transfer.Fetch(ctx, srv.Client(), f.files.store, transfer.Request{URL: srv.URL + "/" + v.Name, AllowedHost: u.Host, Name: v.Name, Size: v.Size, SHA256: v.SHA256})
	}
}

func TestWeek10_FailedTransfersKeepCommittedFileAndVersion(t *testing.T) {
	f := newBookFixture(t)
	old := []byte("committed v1\n")
	f.local(t, "f.txt", old)
	good := []byte("remote content\n")
	p := proposal("f.txt", good, 5, "node-b")
	cases := map[string]http.HandlerFunc{
		"corrupt bytes": func(w http.ResponseWriter, r *http.Request) { w.Write(bytes.ToUpper(good)) },
		"truncated": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", fmt.Sprint(len(good)))
			w.Write(good[:4])
		},
		"extra bytes": func(w http.ResponseWriter, r *http.Request) { w.Write(append(good, 'x')) },
		"no length, extra": func(w http.ResponseWriter, r *http.Request) {
			w.Write(good)
			w.(http.Flusher).Flush()
			w.Write([]byte("tail"))
		},
		"error status": func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusNotFound) },
		"redirect":     func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) },
	}
	for name, h := range cases {
		srv := httptest.NewTLSServer(h)
		err := f.book.remoteCommit(context.Background(), "node-b", p, fetchFrom(srv, f, p))
		srv.Close()
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
		if got := f.read(t, "f.txt"); got != string(old) {
			t.Fatalf("%s: committed file changed to %q", name, got)
		}
		if v, _ := f.book.get("f.txt"); v.Version != 1 || v.WriterID != "node-a" {
			t.Fatalf("%s: version changed to %+v", name, v)
		}
		f.noTemp(t)
	}
	// Cancellation mid-transfer: bounded return, old file kept.
	block := make(chan struct{})
	slow := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(good)))
		w.Write(good[:2])
		w.(http.Flusher).Flush()
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	defer close(block)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := f.book.remoteCommit(ctx, "node-b", p, fetchFrom(slow, f, p)); err == nil {
		t.Fatal("cancelled transfer accepted")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("cancellation took %s", d)
	}
	if got := f.read(t, "f.txt"); got != string(old) {
		t.Fatalf("cancelled transfer changed the file to %q", got)
	}
	f.noTemp(t)
	// The good transfer installs bytes first, then the version.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(good) }))
	defer srv.Close()
	if err := f.book.remoteCommit(context.Background(), "node-b", p, fetchFrom(srv, f, p)); err != nil {
		t.Fatal(err)
	}
	if v, _ := f.book.get("f.txt"); v != p || f.read(t, "f.txt") != string(good) {
		t.Fatalf("installed %+v", v)
	}
}

// gated serves data only after release is closed, and reports arrival.
func gated(data []byte, arrived chan<- struct{}, release <-chan struct{}) *httptest.Server {
	return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-release
		w.Write(data)
	}))
}

func TestWeek10_ProposalsAndLocalWritesRespectOwnership(t *testing.T) {
	for _, order := range []string{"older first", "newer first"} {
		t.Run(order, func(t *testing.T) {
			f := newBookFixture(t)
			f.local(t, "r.txt", []byte("local v1\n"))
			v3, v5 := []byte("remote v3\n"), []byte("remote v5\n")
			p3, p5 := proposal("r.txt", v3, 3, "node-b"), proposal("r.txt", v5, 5, "node-c")
			first, second := p3, p5
			firstData, secondData := v3, v5
			if order == "newer first" {
				first, second, firstData, secondData = p5, p3, v5, v3
			}
			arrived := make(chan struct{}, 2)
			rel1, rel2 := make(chan struct{}), make(chan struct{})
			s1, s2 := gated(firstData, arrived, rel1), gated(secondData, arrived, rel2)
			defer s1.Close()
			defer s2.Close()
			errs := make(chan error, 2)
			go func() { errs <- f.book.remoteCommit(context.Background(), "node-b", first, fetchFrom(s1, f, first)) }()
			<-arrived // the first proposal holds the name and is downloading
			go func() { errs <- f.book.remoteCommit(context.Background(), "node-c", second, fetchFrom(s2, f, second)) }()
			time.Sleep(50 * time.Millisecond)
			select {
			case <-arrived:
				t.Fatal("second download started while the first owned the name")
			default:
			}
			close(rel1)
			close(rel2)
			for i := 0; i < 2; i++ {
				if err := <-errs; err != nil && !errors.Is(err, errNotWinner) {
					t.Fatal(err)
				}
			}
			if v, _ := f.book.get("r.txt"); v != p5 || f.read(t, "r.txt") != string(v5) {
				t.Fatalf("final %+v content %q, want version 5", v, f.read(t, "r.txt"))
			}
		})
	}
	// A local write racing a remote install waits, then takes a version
	// above the installed one.
	f := newBookFixture(t)
	f.local(t, "x.txt", []byte("v1\n"))
	remote := []byte("remote v9\n")
	p9 := proposal("x.txt", remote, 9, "node-b")
	arrived, release := make(chan struct{}, 1), make(chan struct{})
	s := gated(remote, arrived, release)
	defer s.Close()
	done := make(chan error, 1)
	go func() { done <- f.book.remoteCommit(context.Background(), "node-b", p9, fetchFrom(s, f, p9)) }()
	<-arrived
	var wg sync.WaitGroup
	var lv syncstate.Versioned
	wg.Add(1)
	go func() { defer wg.Done(); lv = f.local(t, "x.txt", []byte("local after\n")) }()
	time.Sleep(50 * time.Millisecond)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if lv.Version != 10 || f.read(t, "x.txt") != "local after\n" {
		t.Fatalf("local write after remote v9 got version %d", lv.Version)
	}
}

func TestWeek10_EquivocationIsQuarantinedAndPersisted(t *testing.T) {
	f := newBookFixture(t)
	mine := []byte("mine\n")
	f.local(t, "q.txt", mine)
	// Same writer and version as the local record, different digest.
	bad := proposal("q.txt", []byte("other\n"), 1, "node-a")
	called := false
	err := f.book.remoteCommit(context.Background(), "node-b", bad, func(context.Context) (storage.Metadata, error) { called = true; return storage.Metadata{}, nil })
	if !errors.Is(err, syncstate.ErrEquivocation) || called {
		t.Fatalf("equivocation: err=%v fetch called=%v", err, called)
	}
	if f.read(t, "q.txt") != string(mine) {
		t.Fatal("local file changed")
	}
	st := f.book.status()["quarantine"].([]quarantined)
	if len(st) != 1 || st[0].Remote != bad || st[0].Peer != "node-b" {
		t.Fatalf("quarantine %+v", st)
	}
	// Persisted: a reload keeps the evidence.
	list, _ := f.files.store.Snapshot()
	b2, err := loadVersionBook(f.dir, "node-a", list)
	if err != nil {
		t.Fatal(err)
	}
	if q := b2.status()["quarantine"].([]quarantined); len(q) != 1 {
		t.Fatalf("quarantine lost on reload: %+v", q)
	}
}

func TestWeek10_RestartRulesForVersions(t *testing.T) {
	f := newBookFixture(t)
	a := f.local(t, "a.txt", []byte("a\n"))
	f.local(t, "b.txt", []byte("b\n"))
	// A file changed while the node was stopped (or committed just before a
	// crash) gets a fresh local version; an unchanged file keeps its version.
	os.WriteFile(filepath.Join(f.dir, "files", "b.txt"), []byte("changed\n"), 0o644)
	st, _ := storage.New(filepath.Join(f.dir, "files"), 1024)
	if err := st.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	list, _ := st.Snapshot()
	b2, err := loadVersionBook(f.dir, "node-a", list)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := b2.get("a.txt"); v != a {
		t.Fatalf("unchanged file: %+v", v)
	}
	if v, _ := b2.get("b.txt"); v.Version != 3 || v.SHA256 != hexSum([]byte("changed\n")) {
		t.Fatalf("changed file: %+v", v)
	}
	inc, _ := advanceIncarnation(f.dir, "node-a")
	if inc != 2 {
		t.Fatalf("incarnation %d", inc)
	}
}
