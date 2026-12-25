package engine

import (
	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Each entry executes Next, False and Jump. The final failed Next executes
// False and Zero instead, giving both paths the same fixed cost.
const mapRangeOverhead = 3

// mapRangeEnd matches the compiler's Next, False, body, Jump, Zero loop.
// Keep the end PC only in execution code so a short slice can resume normally.
func (fn *Function) mapRangeEnd(start int) Reg {
	code := fn.Code
	if start+1 >= len(code) {
		return 0
	}
	iter := code[start-1].D
	next, branch := code[start], code[start+1]
	end := int(branch.D)
	if next.Op != OpMapNext || next.A != iter || next.D <= iter && iter-next.D <= next.B ||
		branch.Op != vm.False || branch.A != next.D || end < start+mapRangeOverhead || end >= len(code) ||
		code[end-1].Op != vm.Jump || int(code[end-1].D) != start ||
		code[end].Op != vm.Zero || code[end].D != iter {
		return 0
	}
	if !plan.RegisterLoop(code[:end-1], start+2, iter) {
		block := fn.expandRange(code[start:end-1], iter)
		if block == nil {
			return 0
		}
		if fn.rangeCalls == nil {
			fn.rangeCalls = make(map[Reg]*rangeBlock)
		}
		fn.rangeCalls[branch.D] = block
	}
	return branch.D
}

// Require the full loop plus the terminating Next, False and Zero to fit
// before multiplying. Only the executed instructions consume budget.
func (f *Func) runMapRange(top *Frame, r []Slot, pc, left *int) bool {
	code := top.Fn.ExecutionCode()
	start := *pc
	in := code[start-1]
	end := int(in.B)
	m := r[in.A]
	layout := Kind(m.I).mapLayout()
	if *left < mapRangeOverhead || layout == nil {
		return false
	}
	count, cost := layout.Len(m.X), end-start
	block := top.Fn.rangeCalls[in.B]
	if block != nil {
		if len(f.state.Frames) >= MaxCallFrames || top.childBase() != top.Base+len(r) ||
			top.childBase()+block.slots > len(f.state.Regs) {
			return false
		}
		cost += block.cost
	}
	if count > (*left-mapRangeOverhead)/cost {
		return false
	}
	code = code[:end-1]
	remaining := *left - mapRangeOverhead*(count+1)
	if block != nil {
		f.flushCached(top)
		r = r[:len(r)+block.slots]
		for _, lit := range block.literals {
			r[lit.Index] = lit.Val
		}
		code, start = block.code, 0
		// The expanded body has neither branches nor exits. Account for the
		// call, return and any forwarded copies outside the per-entry loop.
		remaining -= count * block.skipped
	}
	*left = layout.Range(m.X, r, code, start, remaining)
	if block != nil {
		clear(r[top.Fn.Size:])
	}
	r[in.D] = Slot{}
	*pc = end + 1
	return true
}

// A straight-line range may borrow child slots for non-faulting scalar
// helpers. Keep the original instructions for short budgets and observers.
type rangeBlock struct {
	code                 []Instruction
	literals             []Literal
	slots, cost, skipped int
}

func (fn *Function) expandRange(loop []Instruction, iter Reg) *rangeBlock {
	if fn.Module == nil || fn.Size > vm.RegisterSetSize {
		return nil
	}
	var block rangeBlock
	start := 0
	for pc := 2; pc < len(loop); pc++ {
		in := loop[pc]
		if in.Op.IsJump() {
			return nil
		}
		if in.Op != OpCall {
			continue
		}
		callee := fn.Module.code.Funcs[in.A]
		if !callee.Scalar || callee.Leaf == nil || block.slots+callee.Size > plan.LeafSlots ||
			iter >= in.B && int(iter-in.B) < len(callee.Params) {
			return nil
		}
		block.code = append(block.code, loop[start:pc]...)
		start = pc + 1
		block.appendCall(fn.Size, callee, in)
	}
	if start == 0 {
		return nil
	}
	block.code = append(block.code, loop[start:]...)
	if !plan.RegisterLoop(block.code, 2, iter) {
		return nil
	}
	return &block
}

// appendCall gives each site its own constants and temporary slots.
// Parameters read directly from the caller until the final result move.
func (block *rangeBlock) appendCall(size int, callee *Function, in Instruction) {
	base := Reg(size + block.slots)
	block.slots += callee.Size
	block.cost += int(callee.BodyEnd)
	// One move replaces the call. Only the arithmetic remains from the body.
	block.skipped += int(callee.BodyEnd) - len(callee.Leaf.Ops)
	for _, lit := range callee.Literals {
		lit.Index += base
		block.literals = append(block.literals, lit)
	}
	source := func(i Reg) Reg {
		if int(i) < len(callee.Params) {
			return in.B + i
		}
		return base + i
	}
	for _, op := range callee.Leaf.Ops {
		op.D += base
		op.A = source(op.A)
		if op.Op != vm.IAddImm {
			op.B = source(op.B)
		}
		block.code = append(block.code, op)
	}
	block.code = append(block.code, Instruction{Op: vm.Move, D: in.D, A: source(callee.Leaf.Result)})
}
