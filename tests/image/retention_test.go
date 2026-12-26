package image_test

import (
	"bytes"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestExplainEntryPoints(t *testing.T) {
	p := ixgotest.Compile(t, `
 func unused(){}
 var n int
 func init(){ n=1 }
 func helper()int{return leaf()}
 func leaf()int{return n}
 func indirect()int{return 40}
 func apply(f func()int)int{return f()}
 func finish(){}
 func worker(){}
 func Run()int{defer finish(); go worker(); return helper()+apply(indirect)+helper()}
 func Other()int{return helper()}
 `, nil)
	for _, entries := range [][]string{nil, {"Run", "missing"}} {
		if rows, err := x.ExplainEntryPoints(p, entries...); err == nil || rows != nil {
			t.Fatal("accepted invalid roots", entries, rows)
		}
	}
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		before, err := x.MarshalEntryPoints(prog, "Run", "Other")
		if err != nil {
			t.Fatal(err)
		}
		rows, err := x.ExplainEntryPoints(prog, "Run", "Run", "Other")
		if err != nil {
			t.Fatal(err)
		}
		after, err := x.MarshalEntryPoints(prog, "Run", "Other")
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("diagnostics changed image", err)
		}
		q, err := x.LoadBytecode(after)
		if err != nil {
			t.Fatal(err)
		}
		// First reach wins even when a second entry also calls helper.
		// The grandchild leaf must point at helper's new ID.
		want := []struct {
			name, why string
			parent    int
		}{
			{"Run", "entry", -1}, {"Other", "entry", -1}, {"init", "init", -1},
			{"finish", "instruction.defer", 0}, {"worker", "instruction.go", 0},
			{"helper", "instruction.call", 0}, {"apply", "instruction.call", 0},
			{"indirect", "literal.closure", 0}, {"leaf", "instruction.call", 5},
		}
		published, original := q.ExplainPlan(), prog.ExplainPlan()
		if len(rows) != len(want) || len(rows) != len(published) || q.HasFunction("unused") {
			t.Fatal(rows)
		}
		for id, row := range rows {
			w := want[id]
			if row.Name != w.name || row.Reason != w.why || row.Parent != w.parent || row.Instructions <= 0 {
				t.Fatal(id, row, w)
			}
			if published[id].Name != row.Name || original[row.OriginalID].Name != row.Name {
				t.Fatal("incorrect numbering", id, row)
			}
		}
		again, err := x.ExplainEntryPoints(prog, "Run", "Other")
		if err != nil || !slices.Equal(again, rows) {
			t.Fatal("unstable discovery order", err, again)
		}
		if got := ixgotest.Run(t, q, "Run").Int(); got != 42 {
			t.Fatal(got)
		}
	}
}
