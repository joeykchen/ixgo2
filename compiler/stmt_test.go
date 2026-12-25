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
	for _, p := range statePrograms(t, src) {
		for _, budget := range []int{1, engine.DefaultBudget} {
			v, err := invokeGoParity(bindProgram(t, p)("run"), budget)
			if err != nil || v.Int() != 142 {
				t.Fatalf("budget %d: got %v, %v", budget, v, err)
			}
		}
	}
}
