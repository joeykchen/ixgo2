package engine

import (
	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// The implicit return of a void block follows the recorded body.
func (fn *Function) blockCost() int {
	n := int(fn.BodyEnd)
	if len(fn.Results) == 0 {
		n++
	}
	return n
}

// A scalar block can read captured cells and update one at the end.
// No effect can precede a possible fallback.
func (fn *Function) scalarBlock() bool {
	n := fn.blockCost()
	if n == 0 || n > plan.LeafLimit || n > len(fn.Code) || fn.Code[n-1].Op != OpReturn || len(fn.Captures) == 0 && n > 1 {
		return false
	}
	if fn.smallBodyBlocker() != "" || len(fn.Results) == 1 && !fn.Results[0].leafScalar() {
		return false
	}
	for _, k := range fn.Params {
		if !k.leafScalar() {
			return false
		}
	}
	for _, l := range fn.Literals {
		if l.Val.X != nil {
			return false
		}
	}
	// All cell operands must be actual, unchanged captures. An inlined
	// native callback cannot ask the caller to replay a host on a miss.
	var cells vm.RegisterSet
	for _, c := range fn.Captures {
		cells.Add(c.Dst)
	}
	for pc, in := range fn.Code[:n-1] {
		if in.Op == OpWriteCell {
			return pc == n-2 && len(fn.Results) == 0 && cells.Has(in.D)
		}
		if cells.Has(in.D) || !(in.Op == OpReadCell && cells.Has(in.A) || plan.LocalValue(in.Op)) {
			return false
		}
	}
	return true
}

// A direct wrapper forwards the preceding parameters, returning the
// callback's result unchanged. An optional nil guard skips the call.
func (fn *Function) forwardsBlock() bool {
	last := len(fn.Params) - 1
	if last < 0 || fn.Params[last] != Callable || !fn.smallCall() {
		return false
	}
	n := fn.blockCost()
	if (n != 2 && n != 5) || n > len(fn.Code) {
		return false
	}
	call, ret := fn.Code[n-2], fn.Code[n-1]
	if call.Op != OpIndirect || int(call.A) != last || call.B != 0 || ret.Op != OpReturn ||
		len(fn.Results) != 0 && ret.D != call.D {
		return false
	}
	if n == 2 {
		return true
	}
	test, jump := fn.Code[0], fn.Code[1]
	return test.Op == OpNilRef && test.A == call.A && int(test.D) > last &&
		jump.Op == vm.False && jump.A == test.D && jump.D == 3 && fn.Code[2].Op == OpReturn
}

// Only register computations can be evaluated without exposing a frame.
// Dynamic projections and native pointers retain their ordinary checks.
func (cl *Closure) scalarCost() int {
	fn := cl.Fn
	switch fn.FastKind {
	case fastBlock:
		if len(cl.cells) != len(fn.Captures) {
			return 0
		}
		for _, x := range cl.cells {
			p, _ := x.(*Slot)
			if p == nil || p.X != nil {
				return 0
			}
		}
		return fn.blockCost()
	case FastLeaf:
		if p := fn.Leaf; p.Guard == nil && !p.Deref && !p.Borrow && len(p.Fields) == 0 {
			return int(fn.BodyEnd)
		}
	}
	return 0
}

// Charge the original frames even though the callback borrows the first
// free register window. A wrapper and its dynamic target can be watched
// independently.
func (f *Func) inlineBlock(top *Frame, cl *Closure, r []Slot, in Instruction, left *int) bool {
	base := top.childBase()
	room := len(f.state.Regs) - base
	depth, extra := 1, 0
	if in.Op == OpCall {
		wrapper := top.Fn.Module.code.Funcs[in.A]
		n := len(wrapper.Params) - 1
		cl, _ = r[int(in.B)+n].X.(*Closure)
		if cl == nil || len(cl.Fn.Params) != n || len(cl.Fn.Results) != len(wrapper.Results) || !f.canSkipCall(wrapper) {
			return false
		}
		room -= wrapper.Size
		depth++
		extra = 2 // indirect call and return
		if wrapper.Code[0].Op == OpNilRef {
			extra += 2 // nil test and branch
		}
	}
	fn := cl.Fn
	cost := cl.scalarCost()
	if cost == 0 || *left < cost+extra || room < fn.Size || f.state.framesLeft() < depth || !f.canSkipCall(fn) {
		return false
	}
	f.flushCached(top)
	tmp := f.state.Regs[base : base+fn.Size]
	args := r[int(in.B) : int(in.B)+len(fn.Params)]
	cl.runBlock(tmp, args, r[in.D:])
	*left -= cost + extra
	return true
}

// Call only after scalarCost has checked the capture addresses.
func (cl *Closure) runBlock(r, args, dst []Slot) {
	fn := cl.Fn
	if fn.FastKind == FastLeaf {
		fn.Leaf.run(&dst[0], fn, r, args)
		return
	}
	defer clear(r)
	vm.CopyRegisters(r, args)
	fn.loadLiterals(r)
	cl.install(r, false)
	code := fn.Code[:fn.blockCost()]
	for pc := 0; ; {
		in := code[pc]
		switch in.Op {
		case OpReadCell:
			p := r[in.A].X.(*Slot)
			if p.Kind == storage.ViewKind {
				storage.Load(&r[in.D], p)
			} else {
				r[in.D] = *p
			}
		case OpWriteCell:
			p := r[in.D].X.(*Slot)
			if p.X == nil {
				*p = r[in.A]
			} else {
				storage.StoreSlot(p, &r[in.A])
			}
			return // only the implicit return follows the store
		case OpReturn:
			if len(fn.Results) != 0 {
				dst[0] = r[in.D]
			}
			return
		default:
			left := len(code) - pc
			pc = vm.RunValues(code, r, pc, &left, nil, nil, nil, nil)
			continue
		}
		pc++
	}
}
