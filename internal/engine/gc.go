package engine

import (
	"reflect"
	"runtime"

	"github.com/joeykchen/ixgo2/internal/vm"
)

// A mixed caller may enter a scalar helper with a tagged register window.
// The word dispatcher and the wire image keep the original host call.
// Rebinding an image can replace a standard function under the same name.
func (fn *Function) planGC() {
	if len(fn.CallPlans) == 0 {
		return
	}
	for pc, in := range fn.Code {
		if in.Op != vm.Host {
			continue
		}
		call := &fn.CallPlans[in.A]
		if call.Origin.Name == "runtime.GC" && call.binding != nil &&
			reflect.ValueOf(call.binding.voidFn) == reflect.ValueOf(runtime.GC) {
			fn.ensureExec()[pc] = Instruction{Op: OpGC}
		}
	}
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
