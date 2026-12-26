package engine

import "testing"

// The parent may keep a cached sibling while its active child caches a
// grandchild. A budget stop must clear both windows and preserve the child.
func TestNestedFrameCacheBudget(t *testing.T) {
	root, child, leaf := new(Function), new(Function), new(Function)
	mod := newProgram(Code{Funcs: []*Function{root, child, leaf}})
	for _, fn := range mod.code.Funcs {
		fn.Module, fn.Size, fn.Reusable = mod, 1, true
	}
	root.Code = []Instruction{{Op: OpCall, A: 2}, {Op: OpCall, A: 1}, {Op: OpReturn}}
	child.Code = []Instruction{{Op: OpCall, A: 2}, {Op: OpReturn}}
	child.Literals = []Literal{{Val: Slot{Text: "active"}}}
	leaf.Code = []Instruction{{Op: OpReturn}}
	leaf.Literals = []Literal{{Val: Slot{Text: "cached"}}}

	f := NewFunc(&Instance{program: mod}, root)
	f.state.Regs = make([]Slot, 4)
	f.pushEntry()
	left := 5
	if err := ExecuteBatch(f, &left, nil, nil); err != ErrBudget {
		t.Fatal(err)
	}
	if f.state.firstCached != 0 || len(f.state.Frames) != 2 || f.state.top().Base != 2 {
		t.Fatal("unexpected suspended stack", f.state.firstCached, f.state.Frames)
	}
	for _, fr := range f.state.Frames {
		if fr.cachedFn != nil || fr.cachedFn2 != nil {
			t.Fatal("stale cached frame", fr)
		}
	}
	regs := f.state.Regs
	if regs[1] != (Slot{}) || regs[2].Text != "active" || regs[3] != (Slot{}) {
		t.Fatal("bad suspended registers", regs)
	}
	left = 2
	if err := ExecuteBatch(f, &left, nil, nil); err != nil || left != 0 || len(f.state.Frames) != 0 {
		t.Fatal("resume", err, left, f.state.Frames)
	}
}
