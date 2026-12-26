package engine

import (
	"github.com/joeykchen/ixgo2/internal/engine/plan"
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
	if fn.Memo || fn.MethodWrap || fn.HostWrap || fn.Variadic || fn.RangeCell != 0 ||
		n == 0 || n > plan.LeafLimit || n > len(fn.Code) || fn.Size > plan.LeafSlots || fn.Code[n-1].Op != OpReturn ||
		len(fn.Results) > 1 || len(fn.Results) == 1 && !fn.Results[0].leafScalar() || len(fn.Captures) == 0 && n > 1 {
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
	for pc, in := range fn.Code[:n-1] {
		if in.Op == OpReadCell || plan.LocalValue(in.Op) {
			continue
		}
		if in.Op != OpWriteCell || pc != n-2 || len(fn.Results) != 0 {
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
	return test.Op == OpNilRef && test.A == call.A && jump.Op == vm.False && jump.A == test.D && jump.D == 3 && fn.Code[2].Op == OpReturn
}

func (f *Func) inlineBlock(top *Frame, cl *Closure, r []Slot, in Instruction, base, room int, left *int, forward int) bool {
	fn := cl.Fn
	cost, depth := fn.blockCost(), 1
	if forward != 0 {
		depth++
		if forward == 5 {
			forward--
		}
		cost += forward
	}
	if *left < cost || room < fn.Size || f.state.framesLeft() < depth || !f.canElideCalls() {
		return false
	}
	if fn.FastKind != fastBlock && (fn.FastKind != FastLeaf || fn.Leaf.Guard != nil || fn.Leaf.Deref || len(fn.Leaf.Fields) != 0 || fn.Leaf.Borrow) {
		return false
	}
	f.flushCached(top)
	tmp := f.state.Regs[base : base+fn.Size]
	args := r[int(in.B) : int(in.B)+len(fn.Params)]
	if fn.FastKind == FastLeaf {
		fn.Leaf.run(&r[in.D], fn, tmp, args)
	} else {
		ok := cl.runBlock(tmp, args, &r[in.D])
		clear(tmp)
		if !ok {
			return false
		}
	}
	*left -= cost
	return true
}

func (cl *Closure) runBlock(r, args []Slot, dst *Slot) bool {
	fn := cl.Fn
	vm.CopyRegisters(r, args)
	fn.loadLiterals(r)
	cl.install(r, false)
	code := fn.Code[:fn.blockCost()]
	for pc := 0; pc < len(code); {
		in := code[pc]
		switch in.Op {
		case OpReadCell:
			p, _ := r[in.A].X.(*Slot)
			if p == nil || p.X != nil {
				return false
			}
			r[in.D] = *p
		case OpWriteCell:
			p, _ := r[in.D].X.(*Slot)
			if p == nil || p.X != nil || r[in.A].X != nil {
				return false
			}
			*p = r[in.A]
		case OpReturn:
			if len(fn.Results) != 0 {
				*dst = r[in.D]
			}
			return true
		default:
			left := len(code) - pc
			pc = vm.RunValues(code, r, pc, &left, nil, nil, nil, nil)
			continue
		}
		pc++
	}
	return false
}
