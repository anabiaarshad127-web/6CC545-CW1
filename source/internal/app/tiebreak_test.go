package app

// Week 10 conflict policy at version 5 (added after review):
//   1. the higher logical version wins;
//   2. equal versions: the larger writer ID wins (node-c > node-b);
//   3. same writer and version with different content is an equivocation.
// The tests log the records they observe so that the -v transcript shows
// the actual versions, writers and digests.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"example.edu/6cc545/cw1/internal/storage"
	"example.edu/6cc545/cw1/internal/syncstate"
)

// writeFiveTimes writes name five times on an isolated node, so its logical
// clock goes 1..5 and the last write (data) carries version 5.
func writeFiveTimes(t *testing.T, l *lab, n secNode, name string, data []byte) {
	t.Helper()
	writer := l.token(t, "student", "writer")
	for i := 1; i <= 4; i++ {
		if code := putFile(t, l.apiClient(), n.base(), writer, name, []byte(fmt.Sprintf("%s draft %d\n", n.id, i))); code != 201 && code != 200 {
			t.Fatalf("%s draft %d: HTTP %d", n.id, i, code)
		}
	}
	if code := putFile(t, l.apiClient(), n.base(), writer, name, data); code != 201 && code != 200 {
		t.Fatalf("%s final write: HTTP %d", n.id, code)
	}
	v, ok := versionOf(syncOf(t, l, n), name)
	if !ok || v.Version != 5 || v.WriterID != n.id || v.SHA256 != hexSum(data) {
		t.Fatalf("%s isolated record: %+v", n.id, v)
	}
	t.Logf("isolated %s: %s version %d writer %s sha256 %s", n.id, name, v.Version, v.WriterID, v.SHA256[:16])
}

func logRecord(t *testing.T, l *lab, n secNode, name, when string) syncstate.Versioned {
	t.Helper()
	v, _ := versionOf(syncOf(t, l, n), name)
	_, body := content(t, l, n, name)
	t.Logf("%-28s %s: version %d writer %s sha256 %s content %q", when, n.id, v.Version, v.WriterID, short(v.SHA256), body)
	return v
}

func short(s string) string {
	if len(s) > 16 {
		return s[:16]
	}
	return s
}

// TestWeek10_EqualVersionFiveWriterTieBreakBothOrders: node-b and node-c each
// write same.txt at version 5 with different content while isolated. node-a
// then receives the two versions in one order, and in a second cluster in
// the reverse order. In both runs node-c's copy wins on all three nodes.
func TestWeek10_EqualVersionFiveWriterTieBreakBothOrders(t *testing.T) {
	fromB := []byte("content written by node-b at version 5\n")
	fromC := []byte("content written by node-c at version 5\n")
	if hexSum(fromB) == hexSum(fromC) {
		t.Fatal("test contents must differ")
	}
	for _, order := range [][]string{{"node-b", "node-c"}, {"node-c", "node-b"}} {
		t.Run("arrival "+order[0]+" then "+order[1], func(t *testing.T) {
			l := newLab(t)
			nodes := map[string]secNode{"node-a": newSecNode(t, "node-a"), "node-b": newSecNode(t, "node-b"), "node-c": newSecNode(t, "node-c")}
			a := nodes["node-a"]
			// Phase 1: node-b and node-c write in isolation (no seeds, the
			// other nodes are not running).
			for id, data := range map[string][]byte{"node-b": fromB, "node-c": fromC} {
				stop := l.runSecure(t, l.clusterArgs(nodes[id]))
				writeFiveTimes(t, l, nodes[id], "same.txt", data)
				stop()
			}
			// Phase 2: node-a starts empty; the first writer joins it.
			defer l.runSecure(t, l.clusterArgs(a))()
			first, second := nodes[order[0]], nodes[order[1]]
			want1 := map[string][]byte{"node-b": fromB, "node-c": fromC}[first.id]
			defer l.runSecure(t, l.clusterArgs(first, "https://"+a.peer))()
			waitFor(t, "node-a receives "+first.id+"'s version and record", func() bool {
				code, got := content(t, l, a, "same.txt")
				v, ok := versionOf(syncOf(t, l, a), "same.txt")
				return code == 200 && got == string(want1) && ok && v.Version == 5 && v.WriterID == first.id && v.SHA256 == hexSum(want1)
			})
			v := logRecord(t, l, a, "same.txt", "after "+first.id+" arrived")
			if v.Version != 5 || v.WriterID != first.id {
				t.Fatalf("first arrival: %+v", v)
			}
			// Phase 3: the second writer joins. node-c must win everywhere.
			defer l.runSecure(t, l.clusterArgs(second, "https://"+a.peer))()
			for _, n := range []secNode{a, nodes["node-b"], nodes["node-c"]} {
				n := n
				waitFor(t, n.id+" holds node-c's copy and record", func() bool {
					code, got := content(t, l, n, "same.txt")
					v, ok := versionOf(syncOf(t, l, n), "same.txt")
					return code == 200 && got == string(fromC) && ok && v.Version == 5 && v.WriterID == "node-c" && v.SHA256 == hexSum(fromC)
				})
			}
			for _, id := range []string{"node-a", "node-b", "node-c"} {
				v := logRecord(t, l, nodes[id], "same.txt", "after "+second.id+" arrived")
				if v.Version != 5 || v.WriterID != "node-c" || v.SHA256 != hexSum(fromC) {
					t.Fatalf("%s final record: %+v", id, v)
				}
				if q := syncOf(t, l, nodes[id]).Quarantine; len(q) != 0 {
					t.Fatalf("%s quarantined an ordinary tie: %+v", id, q)
				}
			}
		})
	}
}

// TestWeek10_SameWriterSameVersionDifferentContentIsEquivocation: node-a
// already holds (version 5, node-c, X). A peer then offers (version 5,
// node-c, Y). Neither copy may win: nothing is fetched, X stays, and the
// pair is quarantined. The same holds in the reverse order (Y first).
func TestWeek10_SameWriterSameVersionDifferentContentIsEquivocation(t *testing.T) {
	x := []byte("node-c version 5, content X\n")
	y := []byte("node-c version 5, content Y\n")
	for _, tc := range []struct{ first, second []byte }{{x, y}, {y, x}} {
		f := newBookFixture(t)
		in := proposal("eq.txt", tc.first, 5, "node-c")
		err := f.book.remoteCommit(context.Background(), "node-c", in, func(ctx context.Context) (storage.Metadata, error) {
			return f.files.store.Put(ctx, in.Name, bytes.NewReader(tc.first), in.Size, in.SHA256)
		})
		if err != nil {
			t.Fatalf("install first record: %v", err)
		}
		bad := proposal("eq.txt", tc.second, 5, "node-c")
		called := false
		err = f.book.remoteCommit(context.Background(), "node-b", bad, func(context.Context) (storage.Metadata, error) { called = true; return storage.Metadata{}, nil })
		q := f.book.status()["quarantine"].([]quarantined)
		t.Logf("held (5, node-c, %s), offered (5, node-c, %s): error %q, fetched %v, file now %q, quarantined %d",
			short(in.SHA256), short(bad.SHA256), err, called, f.read(t, "eq.txt"), len(q))
		if !errors.Is(err, syncstate.ErrEquivocation) || called {
			t.Fatalf("equivocation not detected: err=%v fetched=%v", err, called)
		}
		if f.read(t, "eq.txt") != string(tc.first) || len(q) != 1 {
			t.Fatal("local copy changed or nothing quarantined")
		}
	}
}
