package syncstate

import (
	"errors"
	"fmt"
	"sort"
)

// MaxRecords bounds one catalogue exchanged between peers.
const MaxRecords = 4096

// Conflict is an equivocation found while planning: the same writer and
// version with different content. It is kept as evidence; neither side is
// chosen.
type Conflict struct {
	Local  Versioned `json:"local"`
	Remote Versioned `json:"remote"`
}

// Plan returns remote winners sorted by name without mutating either input.
// An identical remote version is omitted. Duplicate logical names are invalid.
// Any equivocation makes the whole plan fail with ErrEquivocation; the node
// uses PlanWithConflicts to quarantine those names and continue.
func Plan(local, remote []Versioned) ([]Versioned, error) {
	plan, conflicts, err := PlanWithConflicts(local, remote)
	if err != nil {
		return nil, err
	}
	if len(conflicts) > 0 {
		return nil, fmt.Errorf("%w: %d record(s), first %q", ErrEquivocation, len(conflicts), conflicts[0].Remote.Name)
	}
	return plan, nil
}

// PlanWithConflicts is Plan that reports equivocating names separately
// instead of failing. It performs no I/O and installs nothing.
func PlanWithConflicts(local, remote []Versioned) ([]Versioned, []Conflict, error) {
	if len(local) > MaxRecords || len(remote) > MaxRecords {
		return nil, nil, fmt.Errorf("%w: more than %d records", ErrInvalid, MaxRecords)
	}
	index := func(list []Versioned, side string) (map[string]Versioned, error) {
		m := make(map[string]Versioned, len(list))
		for _, v := range list {
			if err := v.Validate(); err != nil {
				return nil, fmt.Errorf("%s: %w", side, err)
			}
			if _, dup := m[v.Name]; dup {
				return nil, fmt.Errorf("%w: duplicate %s name %q", ErrInvalid, side, v.Name)
			}
			m[v.Name] = v
		}
		return m, nil
	}
	l, err := index(local, "local")
	if err != nil {
		return nil, nil, err
	}
	r, err := index(remote, "remote")
	if err != nil {
		return nil, nil, err
	}
	plan := []Versioned{}
	var conflicts []Conflict
	for name, rv := range r {
		lv, ok := l[name]
		if !ok {
			plan = append(plan, rv)
			continue
		}
		c, err := Compare(rv, lv)
		switch {
		case errors.Is(err, ErrEquivocation):
			conflicts = append(conflicts, Conflict{Local: lv, Remote: rv})
		case err != nil:
			return nil, nil, err
		case c > 0:
			plan = append(plan, rv)
		}
	}
	sort.Slice(plan, func(i, j int) bool { return plan[i].Name < plan[j].Name })
	sort.Slice(conflicts, func(i, j int) bool { return conflicts[i].Remote.Name < conflicts[j].Remote.Name })
	return plan, conflicts, nil
}
