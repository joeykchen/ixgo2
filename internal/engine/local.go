package engine

import (
	"slices"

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
		*dst = *cell
	case OpArrayZero:
		if cell.X == nil {
			cell.X = immediateKind(in.A, in.B).zeroArray()
		}
		*dst = *cell
	case OpBox:
		if cell.Kind() == storage.ViewKind {
			storage.StoreSlot(cell, dst)
		} else {
			*cell = *dst
		}
		*dst = Slot{X: cell}
	}
}

// Limit the storage retained by a handle independently of recursion depth.
const maxFrameCells = 128

// Bound the link-time scan per captured register. Only a declaration in
// the straight-line prefix denotes a single variable throughout the call.
const maxCaptureOps = 128

func (fn *Function) planFrameCells() {
	if (fn.Exec == nil && len(fn.Calls) == 0) || fn.RangeCell != 0 || len(fn.Code) > maxCaptureOps {
		return
	}
	limit := len(fn.Code)
	var targets vm.RegisterSet
	for pc, in := range fn.Code {
		if in.Op == OpLocalAddr {
			return
		}
		if in.Op.IsJump() {
			limit = min(limit, pc, int(in.D))
			if int(in.D) < len(fn.Code) {
				targets.Add(in.D)
			}
		}
	}
	for pc, in := range fn.Code[:limit] {
		if in.Op != OpBox || in.D != in.A || in.D >= maxFrameCells || fn.ExecutionCode()[pc].Op != OpBox {
			continue
		}
		if fn.privateCell(in.D, pc+1, &targets) {
			exec := fn.ensureExec()
			exec[pc] = Instruction{Op: opFrameCell, D: in.D, A: in.A}
			for j := pc + 1; j < len(exec); j++ {
				if exec[j].Op == OpInterfaceBox && exec[j].A == in.D {
					exec[j].Op = opBorrowScalar
					// A zero initial value has no tag. Record the pointer
					// type so a sibling frame can safely reuse the backing cell.
					exec[pc].B = Reg(scalarKind(fn.literalSlot(exec[j].B).X.(*DynamicType).NilPointer))
				}
			}
		}
	}
}

func scalarKind(ptr any) vm.Kind {
	switch ptr.(type) {
	case *int:
		return vm.IntKind
	case *float64:
		return vm.FloatKind
	case *bool:
		return vm.BoolKind
	case *string:
		return vm.TextKind
	}
	return 0
}

// An interface temporary can lend a local scalar cell when its only
// consumer is a synchronous borrowing adapter. Never pass a cell through
// HostPredicate or a frame adapter, which can preserve script identity.
func (fn *Function) borrowsCell(pc int, targets *vm.RegisterSet) bool {
	box := fn.Code[pc]
	lit := fn.literalSlot(box.B)
	if lit == nil || box.A == box.D {
		return false
	}
	typ, _ := lit.X.(*DynamicType)
	if typ == nil || typ.Kind != PointerKind {
		return false
	}
	if scalarKind(typ.NilPointer) == 0 {
		return false
	}
	// Two arguments can be boxed in sequence immediately before a call.
	pc++
	if pc < len(fn.Code) && fn.Code[pc].Op == OpInterfaceBox {
		next := fn.Code[pc]
		if targets.Has(Reg(pc)) || next.A == box.D || next.B == box.D || next.D == box.D {
			return false
		}
		pc++
	}
	if pc >= len(fn.Code) || targets.Has(Reg(pc)) || fn.Code[pc].Op != vm.Host {
		return false
	}
	plan := &fn.CallPlans[fn.Code[pc].A]
	return plan.binding != nil && plan.binding.borrowPair && !plan.Table && plan.Boxed == nil &&
		(plan.X == box.D || plan.Y == box.D) && fn.DeadAfter(box.D, pc+1)
}

// The owner can lend the address to a short host call or a fused literal.
// A second capture in a child could outlive the owner.
func (fn *Function) privateCell(reg Reg, start int, targets *vm.RegisterSet) bool {
	read := false
	check := func(src Reg) { read = read || src == reg }
	captured := false
	for pc := start; pc < len(fn.Code); pc++ {
		in := fn.Code[pc]
		switch {
		case targets != nil && in.Op == OpReturn && pc == int(fn.BodyEnd) && fn.Code[pc-1].Op == OpReturn && !targets.Has(Reg(pc)):
			// The unreachable implicit return has no live result window.
			continue
		case in.Op == OpReadCell && in.D != reg || in.Op == OpWriteCell && in.A != reg:
			continue
		case targets != nil && in.Op == OpInterfaceBox && in.A == reg && fn.borrowsCell(pc, targets):
			captured = true
			continue
		case targets != nil && in.Op == OpClosure && fn.ExecutionCode()[pc].Op == OpClosureCall:
			child := fn.Module.code.Funcs[in.A]
			for _, c := range child.Captures {
				if c.Src == reg {
					if len(child.Code) > maxCaptureOps || !child.privateCell(c.Dst, 0, nil) {
						return false
					}
					captured = true
				}
			}
			// Reject branches into the optional move or call, where
			// a different closure could have a wider argument window.
			end := pc + int(fn.Exec[pc].B)
			call := fn.Code[end]
			if targets.Has(Reg(pc+1)) || targets.Has(Reg(end)) ||
				reg >= call.B && int(reg-call.B) < len(child.Params) {
				return false
			}
			pc = end
			continue
		}
		if w, ok := fn.registerEffects(in, check); !ok || read || int(reg-w.First) < w.Full+w.Partial {
			return false
		}
	}
	return targets == nil || captured
}

// Reserve the existing entry-local prefix. A nested activation owns its
// register indices in the tail. Growth leaves live pointers in the earlier
// backing array, so even a recursive call cannot move a captured variable.
func (s *funcState) frameCell(index int, v Slot, kind vm.Kind) *Slot {
	index += int(s.Entry.localCount)
	if n := index + 1 - len(s.locals); n > 0 {
		s.locals = slices.Grow(s.locals, n)[:index+1]
	}
	p := &s.locals[index]
	if kind != 0 && p.Kind() == storage.ViewKind && storage.Read(*p).Kind() == kind {
		storage.Store(p, v)
	} else {
		*p = v
	}
	return p
}
