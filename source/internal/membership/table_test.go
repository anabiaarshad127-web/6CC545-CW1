package membership

import (
	"errors"
	"testing"
	"time"
)

func TestRejectedInputChangesNothing(t *testing.T) {
	x, _ := New(4, time.Second)
	now := time.Unix(1800000000, 0)
	good := Announcement{ID: "node-b", Address: "https://node-b:9444", Incarnation: 3, Sequence: 7}
	for name, a := range map[string]Announcement{
		"zero incarnation": {ID: "node-b", Address: good.Address, Sequence: 99},
		"zero sequence":    {ID: "node-b", Address: good.Address, Incarnation: 99},
		"plain http":       {ID: "node-b", Address: "http://node-b:9444", Incarnation: 99, Sequence: 99},
		"path in address":  {ID: "node-b", Address: "https://node-b:9444/x", Incarnation: 99, Sequence: 99},
		"bad id":           {ID: "Node B", Address: good.Address, Incarnation: 99, Sequence: 99},
	} {
		if err := x.Accept(a, a.ID, now); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if len(x.Watermarks()) != 0 || len(x.Snapshot()) != 0 {
		t.Fatal("invalid input changed state")
	}
	// An invalid high announcement did not poison the watermark.
	if err := x.Accept(good, "node-b", now); err != nil {
		t.Fatal(err)
	}
	// Equal incarnation, higher sequence: newer. Lower incarnation: replay.
	if err := x.Accept(Announcement{ID: "node-b", Address: good.Address, Incarnation: 3, Sequence: 8}, "node-b", now); err != nil {
		t.Fatal(err)
	}
	if err := x.Accept(Announcement{ID: "node-b", Address: good.Address, Incarnation: 2, Sequence: 100}, "node-b", now); !errors.Is(err, ErrReplay) {
		t.Fatalf("lower incarnation: %v", err)
	}
}

func TestExpiryUsesLocalReceiveTimeAndSnapshotsAreDetached(t *testing.T) {
	x, _ := New(4, 3*time.Second)
	now := time.Unix(1800000000, 0)
	for i, id := range []string{"node-c", "node-b"} {
		x.Accept(Announcement{ID: id, Address: "https://" + id + ":9444", Incarnation: 1, Sequence: 1}, id, now.Add(time.Duration(i)*time.Second))
	}
	s := x.Snapshot()
	if len(s) != 2 || s[0].ID != "node-b" || s[1].ID != "node-c" {
		t.Fatalf("snapshot order %v", s)
	}
	s[0].Address = "changed"
	w := x.Watermarks()
	w["node-b"] = [2]uint64{0, 0}
	if p, _ := x.Get("node-b"); p.Address == "changed" || x.Watermarks()["node-b"][0] != 1 {
		t.Fatal("snapshot or watermarks share memory with the table")
	}
	if got := x.Expire(now.Add(2999 * time.Millisecond)); len(got) != 0 {
		t.Fatalf("expired early: %v", got)
	}
	if got := x.Expire(now.Add(3 * time.Second)); len(got) != 1 || got[0] != "node-c" {
		t.Fatalf("expire: %v", got)
	}
}

func TestRestoreValidatesAndNeverLowers(t *testing.T) {
	x, _ := New(2, time.Second)
	for name, bad := range map[string]map[string][2]uint64{
		"zero":     {"node-b": {0, 1}},
		"bad id":   {"../x": {1, 1}},
		"too many": {"node-b": {1, 1}, "node-c": {1, 1}, "node-d": {1, 1}},
	} {
		if err := x.Restore(bad); err == nil {
			t.Errorf("%s restored", name)
		}
	}
	x.Accept(Announcement{ID: "node-b", Address: "https://node-b:9444", Incarnation: 5, Sequence: 5}, "node-b", time.Now())
	if err := x.Restore(map[string][2]uint64{"node-b": {1, 1}}); err != nil {
		t.Fatal(err)
	}
	if w := x.Watermarks()["node-b"]; w != [2]uint64{5, 5} {
		t.Fatalf("restore lowered a watermark: %v", w)
	}
}
