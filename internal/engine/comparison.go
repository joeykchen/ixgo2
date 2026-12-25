package engine

import "github.com/joeykchen/ixgo2/internal/vm"

// Restrict comparison reuse to local values. A host, a captured cell,
// or a shared variable could change the contents of a live array view.
func (fn *Function) localComparisons() bool {
	if len(fn.Captures) != 0 || len(fn.Calls) != 0 {
		return false
	}
	for _, k := range fn.Params {
		if !k.IsScalar() {
			return false
		}
	}
	for _, in := range fn.Code {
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
		k, fields = k.keyElement(fields)
		return k.valueComparison(fields)
	}
	if k != Structure {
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
	var incoming []int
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
		body := fn.invariantComparison(start, end)
		if body == start {
			continue
		}
		if incoming == nil {
			if !fn.localComparisons() {
				return
			}
			incoming = make([]int, len(fn.Code))
			for _, in := range fn.Code {
				if in.Op.IsJump() {
					incoming[in.D]++
				}
			}
		}
		// Every entry past the loop header must come from inside the body.
		entries := 0
		for pc := start + 1; pc <= end; pc++ {
			entries += incoming[pc]
			if pc != end && fn.Code[pc].Op.IsJump() {
				entries--
			}
		}
		if entries == 0 {
			fn.ensureExec()[end] = Instruction{Op: opInvariantNext, D: Reg(body), A: next.A, B: next.B}
		}
	}
}

func (fn *Function) invariantComparison(start, end int) int {
	var fixed vm.RegisterSet
	cmp := start
	for cmp < end && fn.Code[cmp].Op == OpReadCell {
		in := fn.Code[cmp]
		if in.A == in.D || fixed.Has(in.A) || fixed.Has(in.D) {
			return start
		}
		fixed.Add(in.D)
		fixed.Add(in.A)
		cmp++
	}
	in := fn.Code[cmp]
	if in.Op != OpBuiltin {
		return start
	}
	p, ok := fn.Operations[in.A].plan.(*EqualPlan)
	if !ok || !p.Kind.valueComparison(p.Fields) || fixed.Has(p.Dst) || p.Dst == p.Left || p.Dst == p.Right {
		return start
	}
	for _, load := range fn.Code[start:cmp] {
		if load.D != p.Left && load.D != p.Right {
			return start
		}
	}
	fixed.Add(p.Left)
	fixed.Add(p.Right)
	fixed.Add(p.Dst)
	if fixed.Has(fn.Code[end].A) {
		return start
	}
	for pc := cmp + 1; pc < end; pc++ {
		in := fn.Code[pc]
		if in.Op > vm.Zero || !in.Op.Scalar() {
			return start
		}
		if in.Op.IsJump() {
			if int(in.D) <= pc || int(in.D) > end {
				return start
			}
		} else if fixed.Has(in.D) {
			return start
		}
	}
	return cmp + 1
}
