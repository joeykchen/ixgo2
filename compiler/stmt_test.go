package compiler

import (
	"slices"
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

func TestRangeBoxedOperands(t *testing.T) {
	const src = `
	type count uint
	type item int
	func run() int {
		var key, value any
		var p *[2]item
		total := 0
		for key, _ = range p { total += key.(int) }
		for key = range count(3) { total += int(key.(count)) }
		a := [2]item{10,20}
		for _, value = range &a { total += int(value.(item)) }
		for key, value = range "界z" {
			if value.(rune) == 'z' { total += key.(int) }
		}
		return total
	}`
	checkStatementResult(t, src, 37)
}

func TestRangeTrailingBlank(t *testing.T) {
	const src = `
	func run() int {
		var p *[3]int
		var i, total, calls int
		next := func() *[3]int { calls++; return p }
		for i, (_) = range p { total += i }
		for i, ((_)) = range next() { total += i }
		return 10*calls + total
	}`
	checkStatementResult(t, src, 16)
}

func TestMapRangeArity(t *testing.T) {
	const src = `
	func run() int {
		m := map[int]int{3: 5}
		var k, v, total int
		for _, (_) = range m { total++ }
		for k, _ = range m { total += k }
		for _, v = range m { total += v }
		return total
	}`
	for _, p := range statePrograms(t, src) {
		f := bindProgram(t, p)("run")
		var arities []engine.Reg
		for _, in := range engine.State(f).Entry.Code {
			if in.Op == engine.OpMapNext {
				arities = append(arities, in.B)
			}
		}
		if !slices.Equal(arities, []engine.Reg{0, 1, 2}) {
			t.Fatalf("map range arities = %v", arities)
		}
		for _, budget := range []int{1, engine.DefaultBudget} {
			v, err := invokeGoParity(f, budget)
			if err != nil || v.Int() != 9 {
				t.Fatalf("budget %d: got %v, %v", budget, v, err)
			}
		}
	}
}

func TestExpressionKindReuse(t *testing.T) {
	const src = `
	type Alias int
	func pair(a, b Alias) (Alias, Alias) { return a, b }
	func run() int {
		first := Alias(3)
		row := struct{ Value Alias }{Value: 4}
		sum := first + row.Value
		values := [2]Alias{5, 6}
		ptr := &values
		index := 1
		var boxed any = ptr[index]
		left, right := pair(sum, boxed.(Alias))
		alias := values[:]
		var a, b any = left, right
		if a != any(Alias(7)) || b != any(Alias(6)) {
			return -1
		}
		return int(alias[0]) + int(ptr[index]) + int(left) + int(right)
	}`
	checkStatementResult(t, src, 24)
}
