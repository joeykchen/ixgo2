package compiler

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

// Compound assignment saves the index, then reads the element after the RHS.
func TestCompoundIndexOrder(t *testing.T) {
	const src = `
	type row struct { pad int; a [2]int }
	func run() int {
		rows := []row{{}}
		calls := 0
		index := func() uint { calls++; return 1 }
		change := func() int { rows[0].a[1] = 40; return 2 }
		rows[0].a[index()] += change()
		return 100*calls + rows[0].a[1]
	}`
	checkStatementResult(t, src, 142)
}

func TestShortCircuitCases(t *testing.T) {
	const src = `
	func run() int {
		trace := 0
		probe := func(i int, ok bool) bool { trace = 10*trace + i; return ok }
		switch {
		case probe(1,false) && probe(2,true) || probe(3,false), !(probe(4,true) || probe(5,true)):
			return -1
		case probe(6,true) && (probe(7,true) || probe(8,false)), probe(9,true):
			return trace
		}
		return -2
	}`
	checkStatementResult(t, src, 13467)
}

func checkStatementResult(t *testing.T, src string, want int) {
	t.Helper()
	for _, p := range statePrograms(t, src) {
		for _, budget := range []int{1, engine.DefaultBudget} {
			v, err := invokeGoParity(bindProgram(t, p)("run"), budget)
			if err != nil || v.Int() != want {
				t.Fatalf("budget %d: got %v, %v, want %d", budget, v, err, want)
			}
		}
	}
}
