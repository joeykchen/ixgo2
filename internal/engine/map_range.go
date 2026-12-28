package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Each entry executes Next, False and Jump. The final failed Next executes
// False and Zero instead, giving both paths the same fixed cost.
const mapRangeOverhead = 3

// planMapRange matches the compiler's Next, False, body, Jump, Zero loop.
// A real cursor can be reused even when the body may suspend or panic.
// Batch register-only bodies and a leading read with a known fault PC.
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

	// A cursor without a bounded body uses ordinary Next dispatch.
	exec := fn.ensureExec()
	exec[start-1].Op = opMapCursor
	exec[end] = Instruction{Op: opMapEnd, D: iter}
	switch {
	case registers:
		exec[end].A = mapChunkBody(code[:end], start)
	case block != nil:
		if fn.rangeCalls == nil {
			fn.rangeCalls = make(map[Reg]*rangeBlock)
		}
		fn.rangeCalls[branch.D] = block
	default:
		read := mapRangeRead(code[:end-1], start, iter)
		if read == 0 {
			return
		}
		exec[end].B = read
	}
	if block == nil {
		exec[start].Op = opMapChunk
	}
	exec[start-1].B = branch.D
}

// A slice read may trap. Accept one after the leading copies when the
// remaining body only touches registers. reusableMapCursor already proved
// that no instruction can access or replace the iterator.
func mapRangeRead(code []Instruction, start int, iter Reg) Reg {
	for pc := start + 2; pc < len(code); pc++ {
		in := code[pc]
		if in.Op.IsCopy() && in.B == 0 {
			continue
		}
		seq := sequenceFor(in.Op)
		if seq != nil && seq.Get == in.Op && seq.Elem.IsScalar() && plan.RegisterLoop(code, pc+1, iter) {
			return Reg(pc)
		}
		break
	}
	return 0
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
	if *left < mapRangeOverhead {
		return false
	}
	marker := code[end]
	next := code[start]
	layout, data := mapStorage(m)
	block := top.Fn.rangeCalls[in.B]
	count, cost := len(data), end-start
	if layout != nil {
		if marker.B != 0 {
			return false
		}
		count = layout.Len(m.X)
	} else if block != nil {
		return false
	}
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
	remaining := *left - mapRangeOverhead*(count+1)
	switch {
	case count == 0:
		r[next.D].PutBool(false)
		*left = remaining
	case marker.A != 0 && isMapCount(code[:end], start):
		// No keys escape and the entire loop fits before the next poll.
		applyMapCount(r, code[start+2], count)
		r[next.D].PutBool(false)
		*left = remaining - count
	case layout == nil:
		if next.B == 0 || !Kind(m.I).IsScalar() {
			return false
		}
		runScriptMapRange(m, r, code[:end+1], start, pc, left)
		*left -= mapRangeOverhead
	default:
		body := code[:end-1]
		var copies []Instruction
		if block != nil {
			f.flushCached(top)
			r = r[:len(r)+block.slots]
			for _, lit := range block.literals {
				r[lit.Index] = lit.Val
			}
			// Charge the call and return outside the expanded body.
			start, body = 0, block.code
			remaining -= count * block.skipped
		} else if marker.A != 0 {
			copies = code[start+2 : marker.A]
		}
		out, n := mapRangeTargets(r, next, copies, Kind(m.I))
		first := start + 2 + n
		remaining -= count * n
		if data, ok := m.X.(map[int]int); ok && marker.A != 0 && next.B == 2 {
			*left = runIntMapRange(data, out, r, body, first, remaining)
		} else {
			*left = layout.Range(m.X, out, vm.BindValues(body, r, first), remaining)
		}
		restoreMapOutputs(r, copies[:n])
		if block != nil {
			clear(r[top.Fn.Size:])
		}
	}
	r[in.D] = Slot{}
	*pc = end + 1
	return true
}

// Script maps with scalar keys store the native key and the complete value
// slot. The register-only suffix cannot grow the stack or change the map.
func runScriptMapRange(m Slot, r []Slot, code []Instruction, start int, pc, left *int) {
	end := len(code) - 1
	read := int(code[end].B)
	next := code[start]
	body := start + 2
	var load Instruction
	var seq *SequenceOps
	if read != 0 {
		load = code[read]
		seq = sequenceFor(load.Op)
		load.Op = seqGet
		body = read + 1
		*pc = body
	}
	out := r[next.D : next.D+1+next.B]
	loop := vm.BindValues(code[:end-1], r, body)
	step := func() {
		out[0].PutBool(true)
		// Charge the header and the read, but not the back edge, on fault.
		*left -= body - start
		if seq != nil {
			for _, cp := range code[start+2 : read] {
				cp.CopyTo(&r[cp.D], &r[cp.A])
			}
			seq.step(r, load)
		}
		loop.Run(left)
		*left--
	}
	if it, ok := m.X.(*mapCursor); ok {
		key := reflect.ValueOf(&out[1].X).Elem()
		var val reflect.Value
		if next.B == 2 {
			val = reflect.ValueOf(&out[2]).Elem()
		}
		for *left >= end-start {
			if !it.Next() {
				out[0].PutBool(false)
				*left -= 2
				*pc = end
				return
			}
			key.SetIterKey(&it.MapIter)
			if next.B == 2 {
				val.SetIterValue(&it.MapIter)
			}
			out[1] = scalarSlot(reflect.ValueOf(out[1].X))
			step()
		}
		*pc = start
		return
	}
	for key, value := range entries(m.X) {
		if next.B == 2 {
			out[2] = value
		}
		out[1] = scalarSlot(reflect.ValueOf(key))
		step()
	}
	out[0].PutBool(false)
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
		if op.Op.HasRegisterB() {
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
		if !in.Op.IsCopy() || in.B != 0 ||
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

// Direct ranges and resumed chunks can forward leading copies until a
// type mismatch. The caller restores the original outputs after a nonempty batch.
func mapRangeTargets(r []Slot, next Instruction, copies []Instruction, k Kind) (storage.MapOutputs, int) {
	out := storage.MapOutputs{OK: &r[next.D]}
	if next.B > 0 {
		out.Key = &r[next.D+1]
	}
	if next.B > 1 {
		out.Value = &r[next.D+2]
	}
	for i, cp := range copies {
		dst, kind := &out.Key, k.key()
		if cp.A == next.D+2 {
			dst, kind = &out.Value, k.Elem()
		}
		if !mapCopyMatches(cp.Op, kind) {
			return out, i
		}
		*dst = &r[cp.D]
	}
	return out, len(copies)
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
	cursor := iter.X.(*mapCursor)
	it := &cursor.MapIter
	out := r[next.D : next.D+1+next.B]
	k := Kind(iter.I)
	copies := code[start+2 : body]
	targets, n := mapRangeTargets(r, next, copies, k)
	if n != len(copies) {
		mapNext(*iter, out)
		return start + 1, left - 1
	}

	out[0].PutBool(it.Next())
	if !out[0].Bool() {
		return end, left - 2
	}
	if isMapCount(code, start) {
		left = runMapCount(it, r, code[body], left, cost)
	} else {
		var key, value reflect.Value
		if next.B > 0 {
			key = cursor.target(targets.Key, k.key())
		}
		if next.B > 1 {
			value = cursor.target(targets.Value, k.Elem())
		}
		charge := mapRangeOverhead + len(copies)
		loop := vm.BindValues(code[:end-1], r, body)
		for {
			if next.B > 0 {
				key.SetIterKey(it)
				cursor.commit(targets.Key)
				if next.B > 1 {
					value.SetIterValue(it)
					cursor.commit(targets.Value)
				}
			}
			left -= charge
			loop.Run(&left)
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
	out[0].PutBool(false)
	return end, left - 2
}

// Both whole ranges and cursor batches can fold the same one-add body.
// The caller has already proved that the body preserves Next's outputs.
func isMapCount(code []Instruction, start int) bool {
	return code[start].B == 0 && len(code)-start == mapRangeOverhead+1 && code[start+2].Op == vm.IAdd
}

// A count loop needs no key or value. Still advance the real iterator
// because the map may change between slices.
func runMapCount(it *reflect.MapIter, r []Slot, add Instruction, left, cost int) int {
	for n := 1; ; n++ {
		left -= cost
		if left < cost || !it.Next() {
			applyMapCount(r, add, n)
			return left
		}
	}
}

// The batch has at least one row. Only an accumulator with a distinct,
// invariant step can be multiplied by the number of rows.
func applyMapCount(r []Slot, add Instruction, n int) {
	dst, x, y := &r[add.D], &r[add.A], &r[add.B]
	if dst == y {
		x, y = y, x
	}
	if dst == x && dst != y {
		dst.PutInt(dst.I + n*y.I)
		return
	}
	for range n {
		dst.PutInt(x.I + y.I)
	}
}

// The plan proves that Next's temporary outputs and forwarded destinations
// survive each body. Initialize their tags once before writing integer fields.
func runIntMapRange(data map[int]int, out storage.MapOutputs, r []Slot, code []Instruction, body, left int) int {
	key, value := out.Key, out.Value
	*key, *value = vm.Integer(0), vm.Integer(0)
	out.OK.PutBool(true)
	loop := vm.BindValues(code, r, body)
	if ops := loop.IntOps(); len(ops) != 0 {
		left -= len(data) * len(ops)
		for k, v := range data {
			key.I, value.I = k, v
			ops[0].RunInt()
			if len(ops) == 2 {
				ops[1].RunInt()
			}
		}
	} else {
		for k, v := range data {
			key.I, value.I = k, v
			vm.RunValues(code, r, body, &left)
		}
	}
	out.OK.PutBool(false)
	return left
}
