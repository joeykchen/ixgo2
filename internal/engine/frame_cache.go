package engine

import (
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Only reusable functions leave a cached window on return. Observers
// may still require a fresh window for this particular call.
func (f *Func) pushCall(top *Frame, callee *Function, env *Closure, args []Slot, base int, dst Reg, reuse bool) {
	var cached *Closure
	switch {
	case reuse && callee == top.cachedFn:
		cached = top.cachedEnv
		top.cachedFn, top.cachedEnv = nil, nil
	case reuse && callee == top.cachedFn2:
		cached, base = top.cachedEnv2, top.cached2Base
		top.cachedFn2, top.cachedEnv2, top.cached2Base = nil, nil, 0
	default:
		f.pushFresh(top, callee, env, args, base, dst)
		return
	}
	next := base + callee.Size
	childRegs := f.state.Regs[base:next]
	if len(args) != 0 {
		vm.CopyRegisters(childRegs, args)
	}
	if env != nil && env != cached {
		env.install(childRegs, true)
	}
	for _, z := range callee.resetRegs {
		childRegs[z] = Slot{}
	}
	// Leave the second window untouched when reusing the first.
	if top.cachedFn2 != nil {
		next = top.cached2Base + top.cachedFn2.Size
	}
	f.state.Frames = append(f.state.Frames, Frame{Fn: callee, env: env, Base: base, nextBase: next, dst: dst})
}

//go:noinline
func (f *Func) flushFrameCache(fr *Frame) {
	if c := fr.cachedFn; c != nil {
		b := fr.childBase()
		clear(f.state.Regs[b : b+c.Size])
		fr.cachedFn = nil
		fr.cachedEnv = nil
	}
	if c2 := fr.cachedFn2; c2 != nil {
		clear(f.state.Regs[fr.cached2Base : fr.cached2Base+c2.Size])
		fr.cachedFn2 = nil
		fr.cachedEnv2 = nil
		fr.cached2Base = 0
	}
}

func (f *Func) flushTopCache() {
	if len(f.state.Frames) == 0 {
		return
	}
	f.flushCached(&f.state.Frames[len(f.state.Frames)-1])
}

func (f *Func) flushCached(top *Frame) {
	if top.cachedFn != nil || top.cachedFn2 != nil {
		f.flushFrameCache(top)
	}
}

func (f *Func) flushAllCaches() {
	for i := range f.state.Frames {
		f.flushCached(&f.state.Frames[i])
	}
}

//go:noinline
func (f *Func) pushFresh(top *Frame, callee *Function, env *Closure, args []Slot, base int, dst Reg) {
	targetBase := base
	if top.cachedFn != nil && top.cachedFn2 == nil && callee != top.cachedFn && callee.Reusable {
		if b2 := base + top.cachedFn.Size; b2+callee.Size <= len(f.state.Regs) {
			targetBase = b2
		}
	}
	if targetBase == base && (top.cachedFn != nil || top.cachedFn2 != nil) {
		f.flushFrameCache(top)
	}
	if len(args) != 0 {
		vm.CopyRegisters(f.state.Regs[targetBase:], args)
	}
	f.state.Push(callee, targetBase, dst)
	if env != nil {
		f.state.Frames[len(f.state.Frames)-1].env = env
		env.install(f.state.Regs[targetBase:targetBase+callee.Size], true)
	}
}

// Only box multiple values at the host boundary.
func (inst *Instance) returnValue(results []Slot, kinds []Kind) (Value, error) {
	switch len(results) {
	case 0:
		return Value{}, nil
	case 1:
		return inst.expose(results[0], kinds[0])
	}
	out := make([]Value, len(results))
	for i, v := range results {
		value, err := inst.expose(v, kinds[i])
		if err != nil {
			return Value{}, err
		}
		out[i] = value
	}
	return Value{Slot{X: out}, Tuple}, nil
}
