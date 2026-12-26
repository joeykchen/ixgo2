package engine

import (
	"runtime"
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestRuntimeHostPlans(t *testing.T) {
	var fn Function
	fn.CallPlans = []HostCallPlan{
		{output: true},
		{HostCall: HostCall{Origin: HostOrigin{Name: "runtime.GC"}}, binding: &hostBinding{voidFn: runtime.GC}},
	}
	fn.Code = []Instruction{{Op: vm.Host, D: 1}, {Op: vm.Host, A: 1}}
	fn.planRuntimeHosts(true)
	want := []Instruction{{Op: opInstanceHost, D: 1}, {Op: OpGC}}
	for pc, in := range want {
		if fn.ExecutionCode()[pc] != in || fn.Code[pc].Op != vm.Host {
			t.Fatalf("pc %d: execution %v, original %v", pc, fn.ExecutionCode()[pc], fn.Code[pc])
		}
	}
}

func TestGCRootProtection(t *testing.T) {
	var fn Function
	fn.Size = 8
	fn.Params = []Kind{PointerKind}
	fn.Captures = []Capture{{Dst: 1}}
	fn.Literals = []Literal{{Index: 2}}
	fn.Refs = []DebugRef{{PC: 3, Src: 6}}
	fn.Code = []Instruction{
		{Op: OpLocalAddr, A: 3},
		{Op: OpGC},
		{Op: OpArrayAddr, A: 4},
		{Op: vm.Move, A: 5},
		{Op: OpReturn},
	}
	var regs [8]Slot
	for i := range regs {
		regs[i] = Slot{X: "root", Text: "live"}
	}
	fn.releaseDead(regs[:], 2)
	for j, v := range regs {
		live := j < 7
		if (v.X != nil) != live || (v.Text != "") != live {
			t.Errorf("unexpected root at r%d: %+v", j, v)
		}
	}
	for _, in := range []Instruction{{Op: vm.Jump, D: 0}, {Op: OpRangeClose}} {
		fn.Code[3] = in
		regs[7].X = "root"
		fn.releaseDead(regs[:], 2)
		if regs[7].X == nil {
			t.Fatal("dropped root across", in)
		}
	}
}

func TestGCStackGuards(t *testing.T) {
	for name, guard := range map[string]func(*Func){
		"ordinary":  nil,
		"debug":     func(f *Func) { f.state.Instance.SetDebug(func(DebugInfo) {}) },
		"reentry":   func(f *Func) { f.state.Instance.active.Add(1) },
		"coroutine": func(f *Func) { f.state.Caller = new(callStack) },
		"tasks":     func(f *Func) { f.state.group = new(taskGroup) },
		"defer":     func(f *Func) { f.state.Frames[0].pending = new(deferred) },
		"unwind":    func(f *Func) { f.state.Frames[0].fault = new(scriptPanic) },
		"iterator":  func(f *Func) { f.state.Frames[0].Fn.RangeCell = 1 },
		"callback":  func(f *Func) { f.state.Frames[0].Fn.Code[0].Op = OpHostCallback },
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
		if guard != nil {
			guard(&f)
		}
		f.releaseDeadAtGC(1)
		for j, r := range f.state.Regs {
			if (r.X != nil) != (guard != nil) {
				t.Errorf("%s: unexpected root in frame %d", name, j)
			}
		}
	}
}
