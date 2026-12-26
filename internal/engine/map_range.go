package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Each entry executes Next, False and Jump. The final failed Next executes
// False and Zero instead, giving both paths the same fixed cost.
const mapRangeOverhead = 3

// planMapRange matches the compiler's Next, False, body, Jump, Zero loop.
// A real cursor can be reused even when the body may suspend or panic.
// Only non-faulting loops can run as a batch.
func (fn *Function) planMapRange(start int) {
	code := fn.Code
	if start+1 >= len(code) {
		return
	}
	iter := code[start-1].D
	next, branch := code[start], code[start+1]
	end := int(branch.D)
	if next.Op != OpMapNext || next.A != iter || next.D <= iter && iter-next.D <= next.B ||
		branch.Op != vm.False || branch.A != next.D || end < start+mapRangeOverhead || end >= len(code) ||
		code[end-1].Op != vm.Jump || int(code[end-1].D) != start ||
		code[end].Op != vm.Zero || code[end].D != iter {
		return
	}
	registers := plan.RegisterLoop(code[:end-1], start+2, iter)
	var block *rangeBlock
	if !registers {
		block = fn.expandRange(code[start:end-1], iter)
		if block == nil && !fn.reusableMapCursor(start, end, iter) {
			return
		}
	}

	// Store the end PC only for complete native batches. On short budgets
	// only a register loop can still execute a chunk on the live cursor.
	exec := fn.ensureExec()
	exec[start-1].Op, exec[end].Op = opMapCursor, opMapEnd
	if registers || block != nil {
		exec[start-1].B = branch.D
	}
	if registers {
		exec[start].Op = opMapChunk
		exec[end].A = mapChunkBody(code[:end], start)
	} else if block != nil {
		if fn.rangeCalls == nil {
			fn.rangeCalls = make(map[Reg]*rangeBlock)
		}
		fn.rangeCalls[branch.D] = block
	}
}

// Recycling at Zero is safe only when the loop cannot observe or replace
// the iterator. Unknown operands and branches outside the loop opt out.
func (fn *Function) reusableMapCursor(start, end int, iter Reg) bool {
	if fn.Module == nil {
		return false
	}
	for _, in := range fn.Code[start+2 : end-1] {
		if in.Op.IsJump() && (int(in.D) < start || int(in.D) > end) {
			return false
		}
		read := false
		w, ok := fn.registerEffects(in, func(src Reg) { read = read || src == iter })
		if !ok || read || w.First <= iter && int(iter-w.First) < w.Full+w.Partial {
			return false
		}
	}
	return true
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
		if f.state.framesLeft() <= 0 || top.childBase() != top.Base+len(r) ||
			top.childBase()+block.slots > len(f.state.Regs) {
			return false
		}
		cost += block.cost
	}
	if count > (*left-mapRangeOverhead)/cost {
		return false
	}
	marker := code[end]
	code = code[:end-1]
	remaining := *left - mapRangeOverhead*(count+1)
	if block != nil {
		f.flushCached(top)
		r = r[:len(r)+block.slots]
		for _, lit := range block.literals {
			r[lit.Index] = lit.Val
		}
		// The expanded body has neither branches nor exits. Account for the
		// call, return and any forwarded copies outside the per-entry loop.
		*left = layout.Range(m.X, r, block.code, 0, remaining-count*block.skipped)
		clear(r[top.Fn.Size:])
	} else if data, ok := m.X.(map[int]int); count > 1 && ok && marker.Op == opMapEnd && marker.A != 0 && code[start].B == 2 {
		*left = runIntMapRange(data, r, code, start, int(marker.A), remaining)
	} else {
		*left = layout.Range(m.X, r, code, start, remaining)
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

// opMapEnd.A stores the first body PC after any forwarded assignments.
// Keep it zero for ordinary dispatch if the body can change Next's outputs.
func mapChunkBody(code []Instruction, start int) Reg {
	next := code[start]
	first := start + 2
	body := code[first : len(code)-1]
	output := func(r Reg) bool { return r >= next.D && r-next.D <= next.B }
	n := 0
	for _, in := range body[:min(len(body), int(next.B))] {
		if in.Op < vm.Move || in.Op > vm.CopyBool || in.B != 0 ||
			in.A == next.D || !output(in.A) || output(in.D) {
			break
		}
		if n != 0 && (in.A == body[0].A || in.D == body[0].D) {
			break
		}
		n++
	}

	// Forwarded outputs must have a single reader and their destinations must
	// retain the last entry until the end of a slice, including skipped branches.
	copies := body[:n]
	for _, in := range body[n:] {
		w, ok := in.RegisterEffects(func(src Reg) {
			for _, cp := range copies {
				if src == cp.A {
					copies = nil
				}
			}
		})
		if !ok || w.Partial != 0 || w.Full != 0 && output(w.First) {
			return 0
		}
		for _, cp := range copies {
			if w.Full != 0 && w.First == cp.D {
				copies = nil
			}
		}
	}
	return Reg(first + len(copies))
}

// A typed copy can be elided only when it preserves the actual map field.
func mapCopyMatches(op Opcode, k Kind) bool {
	return op == vm.Move || op == vm.CopyInt && k == Integer ||
		op == vm.CopyFloat && k == Floating || op == vm.CopyBool && k == Boolean
}

// Both range paths can bind leading copies directly until a type mismatch.
func mapRangeTargets(next Instruction, copies []Instruction, kinds [2]Kind) ([2]Reg, int) {
	targets := [2]Reg{next.D + 1, next.D + 2}
	for i, cp := range copies {
		j := cp.A - next.D - 1
		if !mapCopyMatches(cp.Op, kinds[j]) {
			return targets, i
		}
		targets[j] = cp.D
	}
	return targets, len(copies)
}

// Leave Next's original outputs in place at every suspension or exit.
func restoreMapOutputs(r []Slot, copies []Instruction) {
	for _, cp := range copies {
		r[cp.A] = r[cp.D]
	}
}

// Execute only complete iterations in this slice. A short tail falls back to
// normal instruction dispatch on the same cursor.
func runMapChunk(r []Slot, code []Instruction, start, body, left int) (int, int) {
	next := code[start]
	iter := &r[next.A]
	end := len(code)
	cost := end - start
	it := &iter.X.(*mapCursor).MapIter
	out := r[next.D : next.D+1+next.B]
	k := Kind(iter.I)
	kinds := [2]Kind{k.key(), k.Elem()}
	copies := code[start+2 : body]
	targets, n := mapRangeTargets(next, copies, kinds)
	if n != len(copies) {
		mapNext(*iter, out)
		return start + 1, left - 1
	}

	out[0].B = it.Next()
	if !out[0].B {
		return end, left - 2
	}
	if next.B == 0 && body == end-2 && code[body].Op == vm.IAdd {
		left = runMapCount(it, r, code[body], left, cost)
	} else {
		var key, value reflect.Value
		if next.B > 0 {
			key = mapTarget(&r[targets[0]], kinds[0])
		}
		if next.B > 1 {
			value = mapTarget(&r[targets[1]], kinds[1])
		}
		charge := mapRangeOverhead + len(copies)
		for {
			if next.B > 0 {
				key.SetIterKey(it)
				if next.B > 1 {
					value.SetIterValue(it)
				}
			}
			left -= charge
			vm.RunValues(code[:end-1], r, body, &left, nil, nil, nil, nil)
			if left < cost || !it.Next() {
				break
			}
		}
	}
	restoreMapOutputs(r, copies)
	if left < cost {
		// Once the last completed row is visible, any positive remainder
		// can execute Next exactly as ordinary dispatch would.
		if left > 0 {
			mapNext(*iter, out)
			return start + 1, left - 1
		}
		return start, left
	}
	out[0].B = false
	return end, left - 2
}

// A count loop needs no key or value. Still advance the real iterator
// because the map may change between slices.
func runMapCount(it *reflect.MapIter, r []Slot, add Instruction, left, cost int) int {
	for {
		r[add.D].PutInt(r[add.A].I + r[add.B].I)
		left -= cost
		if left < cost || !it.Next() {
			return left
		}
	}
}

// The plan proves that Next's temporary outputs and forwarded destinations
// survive each body. Initialize their tags once before writing integer fields.
func runIntMapRange(data map[int]int, r []Slot, code []Instruction, start, body, left int) int {
	next := code[start]
	copies := code[start+2 : body]
	targets, n := mapRangeTargets(next, copies, [2]Kind{Integer, Integer})
	body = start + 2 + n
	key, value := &r[targets[0]], &r[targets[1]]
	*key, *value = vm.Integer(0), vm.Integer(0)
	r[next.D].B = true
	left -= len(data) * n
entries:
	for k, v := range data {
		key.I, value.I = k, v
		for pc := body; pc < len(code); pc++ {
			op := code[pc]
			switch op.Op {
			case vm.IAdd:
				r[op.D].PutInt(r[op.A].I + r[op.B].I)
			case vm.ISub:
				r[op.D].PutInt(r[op.A].I - r[op.B].I)
			case vm.IMul:
				r[op.D].PutInt(r[op.A].I * r[op.B].I)
			default:
				vm.RunValues(code, r, pc, &left, nil, nil, nil, nil)
				continue entries
			}
			left--
		}
	}
	r[next.D].B = false
	restoreMapOutputs(r, copies[:n])
	return left
}
