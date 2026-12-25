package compiler

import (
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

// Inspect the roots directly, without a process-wide memory threshold.
func TestExplicitGCReleasesCallerTemps(t *testing.T) {
	const src = `package main
	import "runtime"
	type block [32]byte
	func collect(){ runtime.GC(); runtime.Breakpoint() }
	func use(x *block) int {
		x[0] = 42
		runtime.GC()
		n := int(x[0])
		runtime.KeepAlive(x)
		x = nil
		collect()
		x = new(block)
		runtime.KeepAlive(x)
		return n
	}
	func run() int { return use(new(block)) }
	`
	for _, p := range programVariants(t, src) {
		if !compiledFunc(p, "collect").Scalar {
			t.Fatal("scalar helper lost its word layout")
		}
		f := bindProgram(t, p)("run")
		if _, err := f.Call(); err != engine.ErrYield {
			t.Fatal(err)
		}
		// At the second GC only the scalar result and literals are live.
		state := engine.State(f)
		for _, fr := range state.Frames {
			for j, r := range state.Regs[fr.Base : fr.Base+fr.Fn.Size] {
				if r.X != nil && !slices.ContainsFunc(fr.Fn.Literals, func(l engine.Literal) bool { return int(l.Index) == j }) {
					t.Errorf("%s r%d retained %T", fr.Fn.Name, j, r.X)
				}
			}
		}
		if v, err := f.Resume(); err != nil || v.Int() != 42 {
			t.Fatal(v, err)
		}
	}
}

func TestExplicitGCRebinding(t *testing.T) {
	p, err := Compile("gc.go", `package main; import "runtime"; func run()string{runtime.GC();return "ok"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	q := relinkHostProgram(t, p, engine.Bindings{"runtime.GC": func() { calls++ }})
	if _, err := bindProgram(t, q)("run").Call(); err != nil || calls != 1 {
		t.Fatal("rebound function skipped", err, calls)
	}
}
