package compiler

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/vm"
	"github.com/joeykchen/ixgo2/runtime"
)

// Inspect the roots directly, without a process-wide memory threshold.
func TestExplicitGCReleasesCallerTemps(t *testing.T) {
	const src = `package main
	import "runtime"
	type block [32]byte
	func collect(){ runtime.GC() }
	func use(x *block) int {
		x[0] = 42
		collect()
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
		bind := bindProgram(t, p)
		if engine.State(bind("collect")).Words == nil {
			t.Fatal("scalar helper lost its word layout")
		}
		f := bind("run")
		f.Budget = 1
		state := engine.State(f)
		gcs := 0
		v, err := f.Call()
		for err == engine.ErrBudget {
			stack := state.Frames
			if top := stack[len(stack)-1]; top.Fn.Name == "collect" && top.PC == 1 {
				gcs++
				if gcs == 2 {
					for _, fr := range stack[:len(stack)-1] {
						for _, in := range fr.Fn.Code[:fr.PC] {
							switch in.Op {
							case engine.OpArrayZero, engine.OpArrayAddr, engine.OpBox, engine.OpInterfaceBox, vm.Move:
								if x := state.Regs[fr.Base+int(in.D)].X; x != nil {
									t.Errorf("%s r%d retained %T", fr.Fn.Name, in.D, x)
								}
							}
						}
					}
				}
			}
			v, err = f.Resume()
		}
		if err != nil || v.Int() != 42 || gcs != 2 {
			t.Fatal(v, err, gcs)
		}
	}
}

func TestExplicitGCRebinding(t *testing.T) {
	p, err := Compile("gc.go", `package main; import "runtime"; func run()string{runtime.GC();return "ok"}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := runtime.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	q, err := (runtime.LoadOptions{}).LoadBytecode(raw, runtime.Bindings{"runtime.GC": func() { calls++ }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bindProgram(t, q)("run").Call(); err != nil || calls != 1 {
		t.Fatal("rebound function skipped", err, calls)
	}
}
