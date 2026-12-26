package engine

import "github.com/joeykchen/ixgo2/internal/vm"

// Only reusable functions leave a cached window on return. Observers
// may still require a fresh window for this particular call.
func (f *Func) pushCall(top *Frame, callee *Function, env *Closure, args []Slot, base int, dst Reg, reuse bool) {
	var cached *Closure
	switch {
	case reuse && callee == top.cachedFn:
		cached = top.cachedEnv
		top.cachedFn, top.cachedEnv = nil, nil
	case reuse && callee == top.cachedFn2:
		cached, base = top.cachedEnv2, int(top.cached2Base)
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
		next = int(top.cached2Base) + top.cachedFn2.Size
	}
	f.state.Frames = append(f.state.Frames, Frame{Fn: callee, env: env, Base: base, nextBase: uint32(next), dst: dst})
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
		b := int(fr.cached2Base)
		clear(f.state.Regs[b : b+c2.Size])
		fr.cachedFn2 = nil
		fr.cachedEnv2 = nil
		fr.cached2Base = 0
	}
}

func (f *Func) flushTopCache() {
	if len(f.state.Frames) == 0 {
		return
	}
	f.flushCached(f.state.top())
}

func (f *Func) flushCached(top *Frame) {
	if top.cachedFn != nil || top.cachedFn2 != nil {
		f.flushFrameCache(top)
	}
}

// Keep a second window only when the two are adjacent.
func (fr *Frame) cacheChild(fn *Function, env *Closure, base int) bool {
	start := fr.childBase()
	switch {
	case base == start && (fr.cachedFn2 == nil || int(fr.cached2Base) == base+fn.Size):
		fr.cachedFn, fr.cachedEnv = fn, env
	case fr.cachedFn != nil && base == start+fr.cachedFn.Size:
		fr.cachedFn2, fr.cachedEnv2, fr.cached2Base = fn, env, uint32(base)
	default:
		return false
	}
	return true
}

func (f *Func) flushAllCaches() {
	first := int(f.state.firstCached)
	if first == 0 {
		return
	}
	f.state.firstCached = 0
	for i := first - 1; i < len(f.state.Frames); i++ {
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
	if targetBase == base {
		f.flushCached(top)
	}
	if len(args) != 0 {
		vm.CopyRegisters(f.state.Regs[targetBase:], args)
	}
	f.state.Push(callee, targetBase, dst)
	if env != nil {
		f.state.top().env = env
		env.install(f.state.Regs[targetBase:targetBase+callee.Size], true)
	}
}

// returnFrame finishes one script frame. Returning from a coroutine
// resumes its caller. Only the outermost frame publishes a host result.
func (f *Func) returnFrame(top *Frame, r []Slot, in Instruction, result *Value, reuse bool) (done bool, err error) {
	f.flushCached(top)
	fn := top.Fn
	childEnv := top.env
	top.history = nil
	top.env = nil
	results := r[int(in.D) : int(in.D)+len(fn.Results)]
	if in.Op == OpMemoReturn {
		f.memoReturn(fn, results)
	}
	parent := f.state.pop()
	if parent == nil {
		if f.state.Caller != nil {
			f.endStack()
			return false, nil
		}
		if result != nil {
			*result, err = f.state.Instance.returnValue(results, fn.Results)
		}
		clear(r)
		return true, err
	}
	if parent.host != nil {
		parent.deliverReply(f.state.Regs, results)
		clear(r)
		return false, nil
	}
	if len(results) != 0 {
		dst := parent.Base + int(top.dst)
		vm.CopyRegisters(f.state.Regs[dst:], results)
	}
	if fn.Reusable && reuse && parent.cacheChild(fn, childEnv, top.Base) {
		// Consuming a window later can leave a conservative bound.
		if depth := uint32(len(f.state.Frames)); f.state.firstCached == 0 || depth < f.state.firstCached {
			f.state.firstCached = depth
		}
	} else {
		clear(r)
	}
	return false, nil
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
