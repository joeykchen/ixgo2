package engine

import "github.com/joeykchen/ixgo2/internal/vm"

// Restrict comparison reuse to local values. A host, a captured cell,
// or a shared variable could change the contents of a live array view.
// Count branch targets while checking that every jump is explicit.
func (fn *Function) localBranches(incoming []int32) bool {
	if len(fn.Captures) != 0 || len(fn.Calls) != 0 {
		return false
	}
	for _, k := range fn.Params {
		if !k.IsScalar() {
			return false
		}
	}
	for _, in := range fn.Code {
		if in.Op.IsJump() {
			incoming[in.D]++
			continue
		}
		switch in.Op {
		case OpReturn, OpUnwind, OpBox, OpReadCell, OpWriteCell, OpNewRecord, OpInitField,
			OpCopyRecord, OpGetField, OpArrayView, OpArrayRead, OpArrayEdit, OpArrayZero, OpArrayEqual:
		case OpBuiltin:
			switch fn.Operations[in.A].plan.(type) {
			case *RecordZero, *EqualPlan, *SequenceCall, *BoundsCheck:
			default:
				return false
			}
		default:
			if in.Op > vm.Zero && sequenceFor(in.Op) == nil {
				return false
			}
		}
	}
	return true
}

func (k Kind) valueComparison(fields []KeyField) bool {
	if k.IsArray() {
		k = k.ArrayElem()
	}
	if !k.ShapedElement() {
		return k.IsScalar() || k == Void
	}
	for _, f := range fields {
		if !f.Kind.valueComparison(f.Fields) {
			return false
		}
	}
	return true
}

// Execute the first comparison normally. Only a counted back edge may
// reuse it, and only across a scalar body that preserves all its registers.
func (fn *Function) planComparisons() {
	if fn.Scalar || fn.Memo || fn.Size > vm.RegisterSetSize || len(fn.Operations) == 0 {
		return
	}
	var incoming []int32
	// Consider disjoint ranges only. Inner loops already preclude reuse.
	last := -1
	for end, next := range fn.Code {
		if next.Op != vm.Next && next.Op != vm.NextImm {
			continue
		}
		start := int(next.D)
		overlaps := start <= last
		last = end
		if overlaps || start >= end {
			continue
		}
		body, jumps := fn.invariantComparison(start, end)
		if body == start {
			continue
		}
		if incoming == nil {
			var small [64]int32
			if len(fn.Code) <= len(small) {
				incoming = small[:len(fn.Code)]
			} else {
				incoming = make([]int32, len(fn.Code))
			}
			if !fn.localBranches(incoming) {
				return
			}
		}
		// Every entry past the loop header must come from inside the body.
		for _, count := range incoming[start+1 : end+1] {
			jumps -= count
		}
		if jumps == 0 {
			fn.ensureExec()[end] = Instruction{Op: opInvariantNext, D: Reg(body), A: next.A, B: next.B}
		}
	}
}

func (fn *Function) invariantComparison(start, end int) (body int, jumps int32) {
	cmp := start
	for cmp < end && fn.Code[cmp].Op == OpReadCell {
		cmp++
	}
	in := fn.Code[cmp]
	if in.Op != OpBuiltin {
		return start, 0
	}
	p, ok := fn.Operations[in.A].plan.(*EqualPlan)
	if !ok || !p.Kind.valueComparison(p.Fields) || p.Dst == p.Left || p.Dst == p.Right {
		return start, 0
	}
	var fixed vm.RegisterSet
	fixed.Add(p.Left)
	fixed.Add(p.Right)
	fixed.Add(p.Dst)
	var loaded vm.RegisterSet
	for _, load := range fn.Code[start:cmp] {
		if loaded.Has(load.D) || fixed.Has(load.A) || load.D != p.Left && load.D != p.Right {
			return start, 0
		}
		loaded.Add(load.D)
		fixed.Add(load.A)
	}
	if fixed.Has(fn.Code[end].A) {
		return start, 0
	}
	for pc := cmp + 1; pc < end; pc++ {
		in := fn.Code[pc]
		if in.Op > vm.Zero || !in.Op.Scalar() {
			return start, 0
		}
		if in.Op.IsJump() {
			jumps++
			if int(in.D) <= pc || int(in.D) > end {
				return start, 0
			}
		} else if fixed.Has(in.D) {
			return start, 0
		}
	}
	return cmp + 1, jumps
}
