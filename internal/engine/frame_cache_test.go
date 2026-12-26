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

func TestCachedFrameOffsets(t *testing.T) {
	var stack callStack
	fn := &Function{Module: new(Program)}
	fn.Size = 1
	stack.Push(fn, MaxSlots-3, 0)
	top := stack.top()
	if top.childBase() != MaxSlots-2 || !top.cacheChild(fn, nil, MaxSlots-2) ||
		!top.cacheChild(fn, nil, MaxSlots-1) || int(top.cached2Base) != MaxSlots-1 {
		t.Fatal("lost high bits in cached register offsets")
	}
}

func TestDeferCacheLimit(t *testing.T) {
	var f Func
	// Count capacity, including a length that would wrap a byte counter.
	for _, n := range []int{128, 255, 256} {
		f.freeDefer(&deferred{args: make([]Slot, 0, n)})
		if f.state.freeDefers != nil || f.state.deferCacheLen != 0 {
			t.Fatalf("cached %d argument slots", n)
		}
	}
	last := &deferred{args: make([]Slot, 0, 127)}
	f.freeDefer(last)
	f.freeDefer(new(deferred))
	if f.state.freeDefers != last || f.state.deferCacheLen != 128 {
		t.Fatal("defer cache exceeded its limit")
	}
	var owner Frame
	if d := f.registerDefer(&f.state.callStack, &owner, nil, nil, nil, 0); d != last || f.state.deferCacheLen != 0 {
		t.Fatal("lost cached defer or its capacity")
	}
}

func TestReusedDeferSnapshot(t *testing.T) {
	var f Func
	var fn Function
	var env Closure
	register := func(fn *Function, env *Closure, args []Slot, dst Reg) *deferred {
		return f.registerDefer(new(callStack), new(Frame), fn, env, args, dst)
	}
	args := []Slot{{X: "saved"}}
	d := register(&fn, &env, args, 3)
	args[0].X = nil
	if d.args[0].X != "saved" {
		t.Fatal("deferred arguments alias caller registers")
	}
	buffer := d.args
	f.freeDefer(d)
	if d.fn != nil || d.env != nil || buffer[0].X != nil {
		t.Fatal("cached defer retained references")
	}
	guard := register(nil, nil, nil, 0)
	if guard != d || len(guard.args) != 0 || guard.dst != 0 {
		t.Fatal("argument-free defer reused stale arguments or destination")
	}
	guard.guard = new(libraryGuard)
	f.freeDefer(guard)
	next := register(&fn, nil, args, 1)
	if next != d || next.guard != nil || next.fn != &fn || len(next.args) != 1 || &next.args[0] != &buffer[0] {
		t.Fatal("lost the argument buffer or retained a guard")
	}
}

func TestFrameCellRelease(t *testing.T) {
	var fn Function
	fn.Module = newProgram(Code{Funcs: []*Function{&fn}})
	fn.Size = 1
	fn.Literals = []Literal{{Val: Slot{X: &fn}}}
	fn.Code = []Instruction{{Op: OpBox}, {Op: OpReturn}}
	fn.ensureExec()[0].Op = opFrameCell
	f := NewFunc(&Instance{program: fn.Module, elideReady: true}, &fn)
	for _, cancel := range []bool{false, true} {
		f.Budget = 1
		if _, err := f.Call(); err != ErrBudget || len(f.state.locals) != 1 || f.state.locals[0].X != &fn {
			t.Fatalf("suspension lost the cell: %v, %v", err, f.state.locals)
		}
		var err error
		if cancel {
			err = f.Cancel()
		} else {
			_, err = f.Resume()
		}
		if err != nil || f.state.locals[0] != (Slot{}) {
			t.Fatalf("cancel=%v: retained cell %v, %v", cancel, f.state.locals, err)
		}
	}
}
