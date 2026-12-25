package engine

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestGCRootProtection(t *testing.T) {
	var fn Function
	fn.Size = 7
	fn.Params = []Kind{PointerKind}
	fn.Captures = []Capture{{Dst: 1}}
	fn.Literals = []Literal{{Index: 2}}
	fn.Code = []Instruction{
		{Op: OpLocalAddr, A: 3},
		{Op: OpGC},
		{Op: OpArrayAddr, A: 4},
		{Op: vm.Move, A: 5},
		{Op: OpReturn},
	}
	var regs [7]Slot
	for i := range regs {
		regs[i] = Slot{X: "root", Text: "live"}
	}
	fn.releaseDead(regs[:], 2)
	for j, v := range regs {
		if (v.X != nil) != (j < 6) || (v.Text != "") != (j < 6) {
			t.Errorf("unexpected root at r%d: %+v", j, v)
		}
	}
	for _, in := range []Instruction{{Op: vm.Jump, D: 0}, {Op: OpRangeClose}} {
		fn.Code[3] = in
		regs[6].X = "root"
		fn.releaseDead(regs[:], 2)
		if regs[6].X == nil {
			t.Fatal("dropped root across", in)
		}
	}
}

func TestGCStackGuards(t *testing.T) {
	for _, skip := range []func(*Func){
		func(f *Func) { f.state.Instance.SetDebug(func(DebugInfo) {}) },
		func(f *Func) { f.state.Instance.active.Add(1) },
		func(f *Func) { f.state.Caller = new(callStack) },
		func(f *Func) { f.state.group = new(taskGroup) },
		func(f *Func) { f.state.Frames[0].pending = new(deferred) },
		func(f *Func) { f.state.Frames[0].fault = new(scriptPanic) },
		func(f *Func) { f.state.Frames[0].Fn.RangeCell = 1 },
		func(f *Func) { f.state.Frames[0].Fn.Code[0].Op = OpHostCallback },
	} {
		var f Func
		i := &Instance{elideReady: true}
		i.active.Store(1)
		f.state.Instance = i
		f.state.Regs = []Slot{{X: 1}, {X: 2}}
		var fn Function
		fn.Size = 1
		fn.Code = []Instruction{{Op: OpCall}, {Op: OpReturn}}
		f.state.Frames = []Frame{{Fn: &fn, PC: 1}, {Fn: &fn, Base: 1}}
		skip(&f)
		f.releaseDeadAtGC(1)
		if f.state.Regs[0].X == nil || f.state.Regs[1].X == nil {
			t.Fatal("swept an observable stack")
		}
	}
}
