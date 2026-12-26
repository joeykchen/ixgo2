package engine

import (
	"reflect"
	"runtime"
	"slices"

	"github.com/joeykchen/ixgo2/internal/vm"
)

// Rebinding an image can replace a standard function under the same name.
func explicitGC(call HostCallPlan) bool {
	return call.Origin.Name == "runtime.GC" && call.binding != nil &&
		reflect.ValueOf(call.binding.voidFn) == reflect.ValueOf(runtime.GC)
}

// A mixed caller may enter a scalar helper with a tagged register window.
// The word dispatcher and the wire image keep the original host call.
func (fn *Function) planGC() {
	if !slices.ContainsFunc(fn.CallPlans, explicitGC) {
		return
	}
	for pc, in := range fn.Code {
		if in.Op == vm.Host && explicitGC(fn.CallPlans[in.A]) {
			fn.ensureExec()[pc] = Instruction{Op: OpGC}
		}
	}
}

// Report whether scheduling a callback changed the runnable queue.
func (f *Func) collect() bool {
	runtime.GC()
	if q := f.state.Instance.finalizers; q != nil {
		runtime.Gosched()
		return !f.state.Instance.interrupt.Stopped() && q.schedule(f)
	}
	return false
}

// Only ordinary direct calls save an unambiguous next instruction.
// Suspended callbacks, coroutines and unwinding frames can still use
// registers through edges outside the instruction stream.
func (f *Func) releaseDeadAtGC(pc int) {
	if !f.canElideCalls() || f.state.Instance.active.Load() != 1 || f.state.Instance.finalizers != nil {
		return
	}
	frames := f.state.Frames
	for j := range frames {
		fr := &frames[j]
		if fr.pending != nil || fr.fault != nil || fr.exiting || fr.deferred || fr.Fn.RangeCell != 0 || fr.Fn.Memo {
			return
		}
		if j+1 < len(frames) && (fr.PC == 0 || fr.Fn.Code[fr.PC-1].Op != OpCall) {
			return
		}
	}
	for j := range frames {
		fr := &frames[j]
		resume := fr.PC
		if j+1 == len(frames) {
			resume = pc
		}
		fr.Fn.releaseDead(f.state.Regs[fr.Base:fr.Base+fr.Fn.Size], resume)
	}
}

// Retain every register read anywhere in the suffix, even after a write.
// A jump out of that suffix or an unknown operand layout keeps the frame.
func (fn *Function) releaseDead(regs []Slot, resume int) {
	if fn.Size > vm.RegisterSetSize {
		return
	}
	var live vm.RegisterSet
	fn.protectStableSlots(&live)
	// A new debugger may attach before the next resume.
	for _, ref := range fn.Refs {
		if int(ref.PC) >= resume {
			live.Add(ref.Src)
		}
	}
	for _, in := range fn.Code[resume:] {
		if in.Op.IsJump() && int(in.D) < resume {
			return
		}
		if in.Op == OpArrayAddr {
			live.Add(in.A)
			continue
		}
		if _, ok := fn.registerEffects(in, live.Add); !ok {
			return
		}
	}
	for j := range regs {
		if !live.Has(Reg(j)) {
			regs[j].X, regs[j].Text = nil, ""
		}
	}
}
