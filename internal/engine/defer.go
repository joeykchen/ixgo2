package engine

import "slices"

// LocalStopArgs is the empty argument window for a non-escaping deferred
// iterator stop. Ordinary zero-argument calls use B=0. B=1 is also a valid
// empty window in every frame, including for older v7 interpreters.
const LocalStopArgs Reg = 1

type deferKind uint8

const (
	ordinaryDefer deferKind = iota + 1
	iteratorStop
)

// Only the zero-argument indirect call reserves this window. An ordinary
// call with arguments can also start at slot one.
func (d *deferred) ownsIterator(in Instruction) bool {
	return in.Op == OpDeferIndirect && in.B == LocalStopArgs && d.fn != nil &&
		d.argc == 0 && len(d.fn.Results) == 0
}

// Each registration freezes the callee and the evaluated argument block.
// Closures keep their captured cells, just as for an ordinary function call.
type deferred struct {
	previous *deferred
	fn       *Function
	env      *Closure
	args     []Slot
	dst      Reg
	kind     deferKind
	argc     uint32 // evaluated arguments precede any captured cells
	guard    *libraryGuard
}

// The cache retains the record and the entire argument buffer.
func (d *deferred) cacheSlots() int { return 1 + cap(d.args) }

func (f *Func) registerDefer(stack *callStack, owner *Frame, fn *Function, env *Closure, args []Slot, dst Reg) *deferred {
	slots := int(stack.deferredSlots) + len(args) + 1
	if slots > MaxSlots {
		panic("deferred call limit exceeded")
	}
	d := f.state.freeDefers
	if d == nil {
		d = &deferred{}
	} else {
		f.state.freeDefers = d.previous
		f.state.deferCacheLen -= uint8(d.cacheSlots())
	}
	// freeDefer clears the guard and resets the argument length.
	d.previous, d.fn, d.env, d.dst = owner.pending, fn, env, dst
	d.kind = ordinaryDefer
	d.argc = uint32(len(args))
	if len(args) != 0 {
		d.args = append(d.args, args...)
	}
	owner.pending = d
	stack.deferredSlots = uint32(slots)
	return d
}

// A deferred literal has no other owner. Keep the cell addresses after the
// evaluated parameters in the same reusable buffer, never the cells' values.
func (d *deferred) capture(r []Slot) {
	d.args = slices.Grow(d.args, len(d.fn.Captures))
	for _, c := range d.fn.Captures {
		d.args = append(d.args, Slot{X: r[c.Src].X})
	}
}

func (d *deferred) enter(f *Func, pc int) {
	f.enter(d.fn, d.env, d.args[:d.argc], d.dst, pc)
	f.state.top().deferred = d.kind
	if cells := d.args[d.argc:]; len(cells) != 0 {
		_, r := f.currentFrame()
		for j, cell := range cells {
			r[d.fn.Captures[j].Dst] = cell
		}
	}
	f.freeDefer(d)
}

// The opaque cell belongs to a single library value. Reuse it across
// calls and allocate a wakeup channel only for contenders or a Once.
type libraryGuard struct {
	epoch      uint64
	wait       chan bool
	held, once bool
}

// Commit both the claim and its frame-scoped release within one VM step.
func (f *Func) acquire(fr *Frame, addr Slot, once bool) Slot {
	cell := f.location(addr, 0)
	g, _ := cell.X.(*libraryGuard)
	// RunInit invalidates suspended owners before their handles are
	// necessarily resumed. A stale owner must not release a new claim.
	epoch := f.state.Instance.epoch
	if g == nil || !once && g.epoch != epoch {
		g = &libraryGuard{once: once, epoch: epoch}
		cell.X = g
	} else if g.epoch != epoch {
		g.release()
	}
	if g.held || g.wait != nil {
		if g.wait == nil {
			g.wait = make(chan bool)
		}
		return Slot{X: g.wait}
	}
	d := f.registerDefer(&f.state.callStack, fr, nil, nil, nil, 0)
	d.guard = g
	g.held = true
	if once {
		g.wait = make(chan bool)
	}
	return Slot{}
}

func (g *libraryGuard) release() {
	if g == nil || !g.held {
		return
	}
	g.held = false
	if g.wait != nil {
		close(g.wait)
		if !g.once {
			g.wait = nil
		}
	}
}

// Limit retained storage after unusually deep defer chains. Argument
// slots may hold host values or closures even after the call returns.
func (f *Func) freeDefer(d *deferred) {
	const maxCachedSlots = 128
	used := int(f.state.deferCacheLen) + d.cacheSlots()
	if used > maxCachedSlots {
		return
	}
	clear(d.args)
	*d = deferred{previous: f.state.freeDefers, args: d.args[:0]}
	f.state.freeDefers = d
	f.state.deferCacheLen = uint8(used)
}

// Both register layouts and direct script panics abandon pending call
// optimizations and start unwinding at the faulting instruction.
func (f *Func) raiseFault(pc int, v any, inAdapter bool) {
	f.state.Cache.Reset()
	if len(f.state.Frames) == 0 {
		panic(v)
	}
	top := f.state.top()
	if p, ok := v.(*scriptPanic); ok && inAdapter {
		f.unwindFrame(top, p, pc)
		return
	}
	f.unwindFrame(top, f.scriptFault(top, pc, v, inAdapter), pc)
}

func (f *Func) unwindFrame(fr *Frame, p *scriptPanic, pc int) {
	end := len(fr.Fn.Code) - 1
	fr.PC = end
	if p == nil {
		// Goexit supersedes an active script panic but never swallows a
		// host cancellation that the caller requested to propagate.
		fr.exiting = true
		if fr.fault != nil && fr.fault.propagate == nil {
			f.releasePanic(fr.fault)
			fr.fault = nil
		}
		return
	}
	// Record only the frames crossed by the fault. A local recover in a
	// deeply recursive call must not copy the entire suspended stack.
	if p.rawFrames != nil {
		p.rawFrames = append(p.rawFrames, rawFrame{fr.Fn, pc})
	}
	p.resume = int(fr.Fn.Code[end].D)
	if old := fr.fault; old != nil {
		p.resume = old.resume
		// A deferred call can already be unwinding nested panics. Append
		// the owner's chain without replacing the deferred call's history.
		p.oldest.previous, p.oldest = old, old.oldest
		if old.propagate != nil {
			p.propagate = old.propagate
		}
	} else if fr.Fn.Code[pc].Op == OpDrain {
		// This return has already evaluated and saved its results.
		p.resume = pc
	}
	if fr.exiting {
		// Recovering a deferred panic resumes Goexit, not an ordinary return.
		p.resume = end
	}
	fr.fault = p
}

// Drop a frame after its defers have drained. The caller resumes unwinding,
// unless a host callback owns the panic or this is the last frame.
func (f *Func) popUnwind(top *Frame) error {
	failure := top.fault
	top.fault, top.history, top.env = nil, nil, nil
	parent := f.state.pop()
	if parent == nil && f.state.Caller != nil {
		f.endStack()
		parent = f.state.top()
	}
	if parent != nil {
		cause := parent.callPC(top)
		if failure != nil && failure.propagate == nil && !top.exiting && parent.host != nil {
			parent.host.fail(failure)
			return nil
		}
		parent.exiting = parent.exiting || top.exiting
		f.unwindFrame(parent, failure, cause)
		return nil
	}
	if failure == nil {
		return ErrGoexitDeadlock
	}
	// No stack cleanup can see this root frame after pop. A host panic
	// or an observer panic can bypass the exit notification in observed.
	defer f.leaveFrame(top)
	defer f.releasePanic(failure)
	if failure.propagate != nil {
		panic(failure.propagate)
	}
	err := failure.materialize()
	f.reportUnhandled(top.Fn, err, failure.explicit)
	return err
}

func (f *Func) recoverValue(skip int) any {
	// A deferred method can pass through one or more receiver adapters.
	// Skip a synthetic builtin wrapper first, then transparent method wrappers.
	i := len(f.state.Frames) - 1 - skip
	if i < 0 || f.state.Frames[i].fault != nil {
		return nil
	}
	for i > 0 && f.state.Frames[i-1].Fn.MethodWrap {
		i--
	}
	if i <= 0 || f.state.Frames[i].deferred == 0 {
		return nil
	}
	parent := &f.state.Frames[i-1]
	p := parent.fault
	if p == nil || p.propagate != nil {
		return nil
	}
	parent.fault = nil
	parent.PC = p.resume
	val := nonNilPanic(p.value)
	f.releasePanic(p)
	return val
}

// A bound os.Exit discards every task without running script defers.
// Preserve a host cancellation even if its defer switched tasks or stacks.
func (f *Func) exit(code int) error {
	defer f.discard()
	for stack := range f.activeStacks {
		for i := range stack.Frames {
			if p := stack.Frames[i].fault; p != nil && p.propagate != nil {
				panic(p.propagate)
			}
		}
	}
	return &ExitError{Code: code}
}
