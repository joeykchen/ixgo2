package engine

import (
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Only instruction families that cannot publish local storage. Borrowing
// leaf calls project fields of a value receiver and return a scalar.
func (fn *Function) localOp(in Instruction) bool {
	switch in.Op {
	case OpReturn, OpUnwind, OpBox, OpReadCell, OpWriteCell, OpNewRecord, OpInitField,
		OpCopyRecord, OpGetField, OpReadRef, OpWriteRef, OpFieldAddr,
		OpArrayView, OpArrayRead, OpArrayEdit, OpArrayZero, OpArrayEqual:
		return true
	case OpCall:
		callee := fn.Module.code.Funcs[in.A]
		return callee.Leaf != nil && callee.Leaf.Borrow
	case OpBuiltin:
		switch p := fn.Operations[in.A].plan.(type) {
		case *RecordZero, *EqualPlan, *BoundsCheck:
			return true
		case *SequenceCall:
			return p.Op == "slice" || p.Op == "address"
		}
		return false
	}
	if seq := sequenceFor(in.Op); seq != nil {
		return in.Op != seq.Make && in.Op != seq.Append
	}
	return in.Op == vm.Move || in.Op <= vm.Zero && in.Op.Scalar()
}

// The straight-line prefix executes at most once per invocation, so two
// distinct live declarations can never share the same cache entry.
func (fn *Function) planLocalStorage() {
	if fn.Scalar || fn.Memo || len(fn.Captures) != 0 || len(fn.Calls) != 0 {
		return
	}
	for _, kinds := range [][]Kind{fn.Params, fn.Results} {
		for _, k := range kinds {
			if !k.wordKind() {
				return
			}
		}
	}
	limit := len(fn.Code)
	for pc, in := range fn.Code {
		if !fn.localOp(in) {
			return
		}
		if in.Op.IsJump() {
			limit = min(limit, pc, int(in.D))
		}
	}
	for pc, in := range fn.Code[:limit] {
		box := Instruction{Op: OpBox, D: in.D, A: in.D}
		boxed := pc+1 < limit && fn.Code[pc+1] == box
		switch in.Op {
		case OpNewRecord:
			fn.cacheLocal(pc)
		case OpArrayZero:
			if !boxed {
				continue
			}
			fn.cacheLocal(pc)
		case OpBuiltin:
			p, ok := fn.Operations[in.A].plan.(*RecordZero)
			if !ok || p.Missing || !p.Kind.RecordArray() || p.Dst != in.D {
				continue
			}
		default:
			continue
		}
		if boxed {
			fn.cacheLocal(pc + 1)
		}
	}
}

func (fn *Function) cacheLocal(pc int) {
	fn.ensureExec()[pc] = Instruction{Op: opLocal, A: fn.localCount}
	fn.localCount++
}

// Retain the address and any detached backing arrays. Reinitialize them
// using exactly the same field and element writes as aggregate assignment.
func (f *Func) initLocal(fn *Function, r []Slot, in Instruction, index Reg) {
	if f.state.locals == nil {
		f.state.locals = make([]Slot, fn.localCount)
	}
	cell := &f.state.locals[index]
	dst := &r[in.D]
	switch in.Op {
	case OpNewRecord:
		zero := r[in.A].X.(*RecordShape).Zero
		if cell.X == nil {
			cell.X = zero.Clone()
		} else {
			storage.Assign(cell.X.(Fields), zero)
		}
		dst.X = cell.X
	case OpArrayZero:
		if cell.X == nil {
			cell.X = immediateKind(in.A, in.B).zeroArray()
		}
		*dst = *cell
	case OpBox:
		if cell.Kind == storage.ViewKind {
			storage.StoreSlot(cell, dst)
		} else {
			*cell = *dst
		}
		*dst = Slot{X: cell}
	}
}
