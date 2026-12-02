package syncstate

import (
	"errors"
	"math"
	"strings"
	"testing"

	"example.edu/6cc545/cw1/internal/storage"
)

func rec(name string, n uint64, w, h string) Versioned {
	return Versioned{Metadata: storage.Metadata{Name: name, Size: 3, SHA256: strings.Repeat(h, 64)}, Version: n, WriterID: w}
}

// Every arrival order of the same proposals selects the same winner.
func TestWinnerIndependentOfArrivalOrder(t *testing.T) {
	recs := []Versioned{rec("f", 2, "node-a", "a"), rec("f", 3, "node-a", "b"), rec("f", 3, "node-c", "c"), rec("f", 1, "node-z", "d")}
	perms := [][]int{{0, 1, 2, 3}, {3, 2, 1, 0}, {2, 0, 3, 1}, {1, 3, 0, 2}}
	for _, p := range perms {
		var cur *Versioned
		for _, i := range p {
			r := recs[i]
			if cur == nil {
				cur = &r
				continue
			}
			plan, err := Plan([]Versioned{*cur}, []Versioned{r})
			if err != nil {
				t.Fatal(err)
			}
			if len(plan) == 1 {
				cur = &plan[0]
			}
		}
		if *cur != recs[2] {
			t.Fatalf("order %v chose %+v", p, *cur)
		}
	}
}

func TestPlanValidationAndConflicts(t *testing.T) {
	bad := rec("f", 1, "node-a", "a")
	bad.SHA256 = "XYZ"
	for name, r := range map[string]Versioned{
		"digest": bad, "version 0": rec("f", 0, "node-a", "a"), "writer": rec("f", 1, "Node A", "a"),
		"name": rec("../f", 1, "node-a", "a"),
	} {
		if _, err := Plan(nil, []Versioned{r}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	local := []Versioned{rec("e", 4, "node-a", "a"), rec("k", 1, "node-a", "a")}
	remote := []Versioned{rec("e", 4, "node-a", "b"), rec("k", 2, "node-b", "c"), rec("n", 1, "node-c", "d")}
	plan, conflicts, err := PlanWithConflicts(local, remote)
	if err != nil || len(plan) != 2 || plan[0].Name != "k" || plan[1].Name != "n" || len(conflicts) != 1 || conflicts[0].Remote.Name != "e" {
		t.Fatalf("plan %v conflicts %v err %v", plan, conflicts, err)
	}
	if _, err := Plan(local, remote); !errors.Is(err, ErrEquivocation) {
		t.Fatalf("Plan with equivocation: %v", err)
	}
	if _, err := Compare(rec("a", 1, "node-a", "a"), rec("b", 1, "node-a", "a")); !errors.Is(err, ErrInvalid) {
		t.Fatal("different names compared")
	}
}

func TestNextVersionOverflow(t *testing.T) {
	if v, err := NextVersion(41); err != nil || v != 42 {
		t.Fatal(v, err)
	}
	if _, err := NextVersion(math.MaxUint64); !errors.Is(err, ErrOverflow) {
		t.Fatal("overflow not detected")
	}
}

// Review case: node-b and node-c both at version 5 with different content.
// node-c wins in either arrival order; the same writer and version with
// different content is an equivocation in either order.
func TestEqualVersionFiveTieBreakAndEquivocation(t *testing.T) {
	b, c := rec("same.txt", 5, "node-b", "b"), rec("same.txt", 5, "node-c", "c")
	for _, order := range [][2]Versioned{{b, c}, {c, b}} {
		plan, err := Plan([]Versioned{order[0]}, []Versioned{order[1]})
		if err != nil {
			t.Fatal(err)
		}
		winner := order[0]
		if len(plan) == 1 {
			winner = plan[0]
		}
		t.Logf("held %s v%d, received %s v%d -> keep %s v%d", order[0].WriterID, order[0].Version, order[1].WriterID, order[1].Version, winner.WriterID, winner.Version)
		if winner != c {
			t.Fatalf("order %s then %s chose %+v", order[0].WriterID, order[1].WriterID, winner)
		}
	}
	x, y := rec("same.txt", 5, "node-c", "c"), rec("same.txt", 5, "node-c", "d")
	for _, order := range [][2]Versioned{{x, y}, {y, x}} {
		_, conflicts, err := PlanWithConflicts([]Versioned{order[0]}, []Versioned{order[1]})
		t.Logf("held node-c v5 %s..., received node-c v5 %s... -> conflicts %d err %v", order[0].SHA256[:4], order[1].SHA256[:4], len(conflicts), err)
		if err != nil || len(conflicts) != 1 {
			t.Fatalf("equivocation not reported: %v %v", conflicts, err)
		}
		if _, err := Compare(order[0], order[1]); !errors.Is(err, ErrEquivocation) {
			t.Fatalf("Compare: %v", err)
		}
	}
}
