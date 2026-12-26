package memo

import (
	"maps"
	"slices"
	"testing"
)

func TestPrune(t *testing.T) {
	g := Graph{
		1:  {Calls: []Call{{Target: 2}, {Target: 4}}},
		2:  {Calls: []Call{{Target: 3}, {Target: 3}}},
		3:  {Calls: []Call{{Target: 2}, {Target: 5}}},
		4:  {},
		5:  {},
		6:  {Calls: []Call{{Target: 6}, {Target: 7}}},
		7:  {Calls: []Call{{Target: 8}}},
		8:  {Calls: []Call{{Target: 9}}},
		10: {Calls: []Call{{Target: 10}, {Target: 2}}, Update: &Update{Mode: Snapshot}},
	}
	g.prune()
	want := []uint16{2, 3, 5}
	if got := slices.Sorted(maps.Keys(g)); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	// Start in the helper to require traversal against the call direction.
	ids, branching := g.component(5)
	slices.Sort(ids)
	if !branching || !slices.Equal(ids, want) {
		t.Fatal(ids, branching)
	}
	if again, _ := g.component(2); len(again) > 0 {
		t.Fatal("duplicate group", again)
	}
}

func TestKeepBranching(t *testing.T) {
	g := Graph{
		0:  {Calls: []Call{{Target: 0}, {Target: 0}}}, // repeated target
		1:  {Calls: []Call{{Target: 1}}},              // linear recursion
		2:  {Calls: []Call{{Target: 3}, {Target: 6}}}, // one recursive call and a shared helper
		3:  {Calls: []Call{{Target: 2}}},
		4:  {Calls: []Call{{Target: 5}, {Target: 5}}},
		5:  {Calls: []Call{{Target: 4}, {Target: 6}}},
		6:  {Calls: []Call{{Target: 7}}},
		7:  {Calls: []Call{{Target: 7}}}, // linear, but needed by the branching group
		8:  {Calls: []Call{{Target: 8}, {Target: 0}}},
		9:  {Calls: []Call{{Target: 10}, {Target: 11}}}, // two different recursive targets
		10: {Calls: []Call{{Target: 9}}},
		11: {Calls: []Call{{Target: 9}}},
		12: {Calls: []Call{{Target: 12}, {Target: 13}}}, // unneeded helper
		13: {},
	}
	g.prune()
	if got := slices.Sorted(maps.Keys(g)); !slices.Equal(got, []uint16{0, 4, 5, 6, 7, 9, 10, 11}) {
		t.Fatal(got)
	}
	// Snapshot aggregation must skip callers removed by the benefit check.
	ids, branching := g.component(6)
	slices.Sort(ids)
	if !branching || !slices.Equal(ids, []uint16{4, 5, 6, 7}) {
		t.Fatal(ids, branching)
	}
	if removed, _ := g.component(2); len(removed) != 0 {
		t.Fatal(removed)
	}
}

func TestForwardedInput(t *testing.T) {
	// f(p,x,y) calls itself and h(x,p), which calls read(p,x).
	// The first direct read is two calls past the recursive function.
	for _, tc := range []struct {
		name               string
		dest, input, prior uint16
		keep               bool
	}{
		{"forwarded", 1, 2, 0, true},
		{"same source", 1, 2, 2, true},
		{"alias", 1, 1, 0, false},
		{"conflict", 1, 2, 3, false},
		{"unproven", 1, 0, 0, false},
		{"changed destination", 3, 2, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := Graph{
				1: {Update: &Update{Input: tc.prior}, Calls: []Call{
					{Target: 1, Sources: [MaxArgs]uint16{1, 2, 3}},
					{Target: 1, Sources: [MaxArgs]uint16{1, 2, 3}},
					{Target: 2, Sources: [MaxArgs]uint16{tc.input, tc.dest}},
				}},
				2: {Update: &Update{Param: 1}, Calls: []Call{{Target: 3, Sources: [MaxArgs]uint16{2, 1}}}},
				3: {Update: &Update{Input: 2}},
			}
			g.prune()
			if tc.keep {
				if len(g) != 3 || g[1].Update.Input != 2 || g[2].Update.Input != 1 {
					t.Fatalf("lost dependency %v", g)
				}
			} else if len(g) != 0 {
				t.Fatalf("kept ambiguous graph %v", g)
			}
		})
	}
}
