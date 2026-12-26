package engine

import "github.com/joeykchen/ixgo2/internal/engine/storage"

// Debuggers, hooks and other running tasks can observe intermediate calls.
func (f *Func) canElideCalls() bool {
	return f.state.Instance.elideReady && f.state.group == nil && f.state.Caller == nil
}

// Recheck at each plan site because host calls can install observers.
func (f *Func) canFuse(parked *bool) bool {
	return parked == nil && f.canElideCalls()
}

// With selective hooks a shortcut may still skip unwatched functions.
// Only the slow path enumerates targets. Recursive summaries require
// canElideCalls because their set of targets is not statically bounded.
func (f *Func) unobserved(calls ...*Function) bool {
	i := f.state.Instance
	if i.debug != nil || i.onPanic != nil || f.state.group != nil || f.state.Caller != nil ||
		i.program != nil && i.program.code.Tracker != nil {
		return false
	}
	if h := i.hooks; h != nil {
		for _, fn := range calls {
			if fn != nil && h.watches(fn) {
				return false
			}
		}
	}
	return true
}

func (f *Func) canSkipCall(calls ...*Function) bool {
	return f.canElideCalls() || f.unobserved(calls...)
}

func (child *Function) capture(r []Slot) *Closure {
	cl := &Closure{Fn: child}
	if n := len(child.Captures); n <= len(cl.inline) {
		cl.cells = cl.inline[:n]
	} else {
		cl.cells = make([]*Slot, n)
	}
	for j, capture := range child.Captures {
		cl.cells[j] = r[capture.Src].X.(*Slot)
	}
	return cl
}

// inlineCall returns true when the call is accounted for. A host leaf
// still needs to run under the batch's fault and interrupt handler.
func (f *Func) inlineCall(top *Frame, callee *Function, r []Slot, in Instruction, base, room int, left *int) (*hostLeaf, bool) {
	a, c := in.D, in.B
	depth := len(f.state.Frames)
	switch callee.FastKind {
	case fastScope:
		return nil, callee.canSkipScope(f, &r[c], depth+1, base+callee.Size)
	case fastGuardExit:
		if g := callee.GuardExit; g.canSkip(f, callee, base, *left, &r[c]) {
			*left -= g.cost
			return nil, true
		}
	case FastLeaf:
		p := callee.Leaf
		if callee.Size > room || !f.allowLeaf(callee, *left) {
			return nil, false
		}
		switch {
		case p.Deref:
			v := borrowCell(storage.ScriptCell(&r[c], p.Result))
			if v == nil {
				return nil, false
			}
			r[a] = *v
			*left -= 2
		case p.Guard != nil:
			r[a] = p.guardedField(f.state.Instance, r[c], left)
		default:
			f.flushCached(top)
			args := r[int(c) : int(c)+len(callee.Params)]
			r[a] = p.run(callee, f.state.Regs[base:base+callee.Size], args)
			*left -= int(callee.BodyEnd)
		}
		return nil, true
	case fastSetter:
		s := callee.setter
		if !s.fits(*left, room, depth) || !f.canSkipCall(callee, s.guardFn) {
			return nil, false
		}
		return nil, s.run(f, &r[c], r[c+1], left, false)
	case fastHostLeaf:
		if f.state.callbackDepth != 0 {
			return nil, false
		}
		p := callee.HostLeaf
		if !p.fits(*left, room, depth) || !f.canSkipCall(callee, p.target, p.guardFn) {
			return nil, false
		}
		*left -= p.cost
		if p.target == nil {
			return nil, true
		}
		return p, true
	}
	return nil, false
}

// A panic must be able to restore the skipped frame. Only direct calls
// carry the function ID of a forwarding wrapper.
func (env *Closure) voidAdapter(f *Func, left, room int) *hostLeaf {
	if f.state.callbackDepth != 0 || len(env.cells) != 0 || env.Fn.FastKind != fastHostLeaf {
		return nil
	}
	p := env.Fn.HostLeaf
	if p.mode == adapterVoid && p.forward == 0 && p.fits(left, room, len(f.state.Frames)) &&
		f.canSkipCall(env.Fn, p.target) {
		return p
	}
	return nil
}
