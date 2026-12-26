package engine

import (
	"slices"
	"testing"
)

// Call two different children, then reuse the first. A stop can leave
// a sibling cached in either window and a grandchild cached deeper down.
func TestNestedFrameCacheBudget(t *testing.T) {
	var root, a, b, leaf Function
	mod := newProgram(Code{Funcs: []*Function{&root, &a, &b, &leaf}})
	for _, fn := range mod.code.Funcs {
		fn.Module, fn.Size, fn.Reusable = mod, 1, true
		fn.Literals = []Literal{{Val: Slot{X: fn}}}
	}
	root.Code = []Instruction{{Op: OpCall, A: 1}, {Op: OpCall, A: 2}, {Op: OpCall, A: 1}, {Op: OpReturn}}
	a.Code = []Instruction{{Op: OpCall, A: 3}, {Op: OpReturn}}
	b.Code = a.Code
	leaf.Code = []Instruction{{Op: OpReturn}}

	f := NewFunc(&Instance{program: mod}, &root)
	f.state.Regs = make([]Slot, 4)
	const steps = 3*4 + 1 // three calls, each with a nested call, then return
	for cut := 1; cut < steps; cut++ {
		f.pushEntry()
		left := cut
		if err := ExecuteBatch(f, &left, nil, nil); err != ErrBudget || f.state.firstCached != 0 {
			t.Fatal(cut, err, f.state.firstCached)
		}
		var want [4]Slot
		for _, fr := range f.state.Frames {
			if fr.cachedFn != nil || fr.cachedFn2 != nil {
				t.Fatal("stale cached frame at step", cut)
			}
			want[fr.Base].X = fr.Fn
		}
		if !slices.Equal(f.state.Regs, want[:]) {
			t.Fatalf("step %d: registers %v, want %v", cut, f.state.Regs, want)
		}
		left = steps - cut
		if err := ExecuteBatch(f, &left, nil, nil); err != nil || left != 0 || len(f.state.Frames) != 0 {
			t.Fatal("resume", cut, err, left, f.state.Frames)
		}
	}
}
