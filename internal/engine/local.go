package engine

import (
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// localSlots returns the storage cost of a private declaration, zero
// for ordinary local operations, and -1 for dynamic allocation or escape.
func (fn *Function) localSlots(in Instruction) int {
	switch in.Op {
	case OpNewRecord:
		if literal := fn.literalSlot(in.A); literal != nil {
			if shape, ok := literal.X.(*RecordShape); ok {
				return 1 + shape.Slots
			}
		}
	case OpBox:
		return 1
	case OpArrayZero:
		return 1 + immediateKind(in.A, in.B).ArrayLen()
	case OpReturn, OpUnwind, OpReadCell, OpWriteCell, OpInitField, OpCopyRecord,
		OpGetField, OpReadRef, OpWriteRef, OpFieldAddr, OpArrayView, OpArrayRead, OpArrayEdit, OpArrayEqual:
		return 0
	case OpCall:
		// A borrowing leaf only projects fields and returns a scalar.
		if leaf := fn.Module.code.Funcs[in.A].Leaf; leaf != nil && leaf.Borrow {
			return 0
		}
	case OpBuiltin:
		switch p := fn.Operations[in.A].plan.(type) {
		case *RecordZero:
			if !p.Missing && p.Kind.RecordArray() && p.Dst == in.D {
				return 1 + p.Shape.ArraySlots(p.Kind.ArrayLen())
			}
		case *EqualPlan, *BoundsCheck:
			return 0
		case *SequenceCall:
			if p.Op == "slice" || p.Op == "address" {
				return 0
			}
		}
	default:
		if in.Op == vm.Move || in.Op <= vm.Zero && in.Op.Scalar() {
			return 0
		}
		if seq := sequenceFor(in.Op); seq != nil && in.Op != seq.Make && in.Op != seq.Append {
			return 0
		}
	}
	return -1
}

// The straight-line prefix executes at most once per invocation, so two
// distinct live declarations can never share the same cache entry.
func (fn *Function) planLocalStorage() {
	if fn.Scalar || fn.Memo || fn.Size > vm.RegisterSetSize || len(fn.Captures) != 0 || len(fn.Calls) != 0 {
		return
	}
	for _, kinds := range [][]Kind{fn.Params, fn.Results} {
		for _, k := range kinds {
			if !k.wordKind() {
				return
			}
		}
	}
	// Bound the storage retained by each handle, including embedded
	// fields. Exclude repeated declarations even if only one is cached.
	const maxLocalSlots = 512
	var slots, end int
	var small [8]Reg
	sites := small[:0]
	limit := len(fn.Code)
	for pc, in := range fn.Code {
		if in.Op.IsJump() {
			limit = min(limit, pc, int(in.D))
			continue
		}
		cost := fn.localSlots(in)
		if cost < 0 || cost > maxLocalSlots-slots {
			return
		}
		if cost == 0 {
			continue
		}
		slots += cost
		end = pc + 1
		if in.Op == OpBox {
			continue
		}
		boxed := end < len(fn.Code) && fn.Code[end] == (Instruction{Op: OpBox, D: in.D, A: in.D})
		// Record arrays already have an immutable zero template.
		// Only the attached cell needs a private slot for its writes.
		if in.Op == OpNewRecord || in.Op == OpArrayZero && boxed {
			sites = append(sites, Reg(pc))
		}
		if boxed {
			sites = append(sites, Reg(end))
		}
	}
	if end > limit || len(sites) == 0 {
		return
	}
	exec := fn.ensureExec()
	for i, pc := range sites {
		exec[pc] = Instruction{Op: opLocal, A: Reg(i)}
	}
	fn.localCount = Reg(len(sites))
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
