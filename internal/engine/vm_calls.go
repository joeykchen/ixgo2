package engine

import (
	"math/bits"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
)

// Debuggers, hooks and other running tasks can observe intermediate calls.
func (f *Func) canElideCalls() bool {
	return f.state.Instance.elideReady && f.state.group == nil && f.state.Caller == nil
}

// Recheck at each plan site because host calls can install observers.
func (f *Func) canFuse(parked *bool) bool {
	return parked == nil && f.canElideCalls()
}

// Only bounded shortcuts can bypass selective hooks. Recursive summaries
// still require canElideCalls because their targets are not statically bounded.
func (f *Func) canSkipCall(fn *Function) bool {
	return f.canElideCalls() || f.unobserved(fn, nil)
}

// Chains belong to the calling function. Several sites can share a caller,
// so a matching bit still requires checking the particular chain.
func (f *Func) unobserved(fn *Function, chain *hostChain) bool {
	if !f.canFilterCalls() {
		return false
	}
	h := f.state.Instance.hooks
	if h == nil {
		return true
	}
	if chain != nil {
		return h.local(fn) && h.selected[fn.ID]&watchChain == 0 || !h.watchesChain(chain)
	}
	if h.local(fn) {
		return h.selected[fn.ID]&(watchFrame|watchChild) == 0
	}
	return !h.watches(fn) && !h.watchesChild(fn)
}

func (f *Func) canFilterCalls() bool {
	return f.state.group == nil && f.state.Caller == nil && !f.state.Instance.observesExecution()
}

// The destination may still hold the previous evaluation of the same
// literal. A closure is immutable: reuse it only for identical cell
// addresses, even if an earlier evaluation escaped into host code.
func (cl *Closure) matches(fn *Function, r []Slot) bool {
	if cl == nil || cl.Fn != fn || len(cl.cells) != len(fn.Captures) {
		return false
	}
	for j, c := range fn.Captures {
		p, ok := cl.cells[j].(*Slot)
		if !ok || r[c.Src].X != p {
			return false
		}
	}
	return true
}

func (child *Function) capture(r []Slot, prev any) *Closure {
	if cl, _ := prev.(*Closure); cl.matches(child, r) {
		return cl
	}
	cl := &Closure{Fn: child}
	if n := len(child.Captures); n <= len(cl.inline) {
		cl.cells = cl.inline[:n]
	} else {
		cl.cells = make([]any, n)
	}
	for j, capture := range child.Captures {
		cl.cells[j] = r[capture.Src].X
	}
	return cl
}

// inlineCall returns true when the call is accounted for. A host leaf
// still needs to run under the batch's fault and interrupt handler.
func (f *Func) inlineCall(top *Frame, callee *Function, r []Slot, in Instruction, base, room int, left *int) (*hostLeaf, bool) {
	a, c := in.D, in.B
	switch callee.FastKind {
	case fastScope:
		return nil, callee.canSkipScope(f, &r[c], f.state.framesLeft()-1, base+callee.Size)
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
			return nil, p.project(f.state.Instance, &r[a], r[c], left)
		default:
			f.flushCached(top)
			args := r[int(c) : int(c)+len(callee.Params)]
			p.run(&r[a], callee, f.state.Regs[base:base+callee.Size], args)
			*left -= int(callee.BodyEnd)
		}
		return nil, true
	case fastSetter:
		s := callee.setter
		if !s.fits(f, *left, room) || !f.canSkipCall(callee) {
			return nil, false
		}
		return nil, s.run(f, &r[c], r[c+1], left, false)
	case fastHostLeaf:
		if f.inCallback() {
			return nil, false
		}
		p := callee.HostLeaf
		if !p.fits(f, *left, room) || !f.canSkipCall(callee) {
			return nil, false
		}
		for mask := p.pass; mask != 0; mask &= mask - 1 {
			if !f.state.Instance.missesInterface(r[c+Reg(bits.TrailingZeros16(mask))].X) {
				return nil, false
			}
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
	if f.inCallback() || len(env.cells) != 0 || env.Fn.FastKind != fastHostLeaf {
		return nil
	}
	p := env.Fn.HostLeaf
	if p.mode == adapterVoid && p.forward == 0 && p.fits(f, left, room) &&
		f.canSkipCall(env.Fn) {
		return p
	}
	return nil
}
