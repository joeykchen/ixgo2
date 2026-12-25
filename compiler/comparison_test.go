package compiler

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/ixgotest/frames"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestComparisonLoops(t *testing.T) {
	const src = `
	type pair struct { x int; y string }
	type row struct { _ int; a [3]float64 }
	func values(n int) int {
		var x, y [5]pair
		s:=0
		for j:=0; j<n; j++ { if x==y { s+=j } }
		return s
	}
	func views(n int) int {
		var x, y row
		v:=x.a[:]
		v[1]=float64(n)
		s:=0
		for j:=0; j<7; j++ { if x!=y { s++ } }
		return s
	}
	func change(n int) int {
		var x, y row
		v:=x.a[:]
		s:=0
		for j:=0; j<n; j++ { if x==y { s++ }; v[1]=float64(j%2) }
		return s
	}
	func dynamic(n int) int {
		var x, y struct{ v any }
		s:=0
		for j:=0; j<n; j++ { if x==y { s++ } }
		return s
	}
	`
	for _, prog := range statePrograms(t, src) {
		bind := bindProgram(t, prog)
		for _, tc := range []struct {
			name    string
			n, want int
			reuse   bool
		}{
			{"values", 7, 21, true},
			{"values", 0, 0, true},
			{"views", 3, 7, true},
			{"views", 0, 0, true},
			{"change", 7, 4, false},
			{"dynamic", 7, 7, false},
		} {
			fn := compiledFunc(prog, tc.name)
			reuse := false
			for pc, in := range fn.Code {
				if in.Op == vm.Next || in.Op == vm.NextImm {
					reuse = fn.ExecutionCode()[pc] != in
				}
			}
			if reuse != tc.reuse {
				t.Errorf("%s: reused comparison=%v, code %v", tc.name, reuse, fn.Code)
			}
			f := bind(tc.name)
			inst := engine.State(f).Instance
			for _, budget := range []int{1, 2, 3, 5, 8, 13, engine.DefaultBudget} {
				val, steps, err := frames.Invoke(f, budget, engine.Int(tc.n))
				if err != nil || val.Int() != tc.want {
					t.Fatalf("%s(%d) budget %d: got %v, %v, want %d", tc.name, tc.n, budget, val, err, tc.want)
				}
				inst.SetFuncHook(func(engine.DebugInfo) {}, nil)
				val, observed, err := frames.Invoke(f, budget, engine.Int(tc.n))
				inst.SetFuncHook(nil, nil)
				if err != nil || val.Int() != tc.want || steps != observed {
					t.Fatalf("%s(%d) budget %d: observed %v, %v, steps %d/%d", tc.name, tc.n, budget, val, err, steps, observed)
				}
			}
		}
	}
}
