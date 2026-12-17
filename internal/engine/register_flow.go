package engine

import "github.com/goplus/ixgo2/internal/vm"

func noFallthrough(op Opcode) bool {
	switch op {
	case vm.Jump, OpReturn, OpExit, opGoexit, OpUnwind, OpPanic:
		return true
	}
	return false
}

// Direct slice instructions share the int slice operand layout. Only
// validation and register analysis use this representative opcode.
func operandLayout(op Opcode) Opcode {
	if opLenI <= op && op <= opAppendAny {
		return opLenI + (op-opLenI)%(seqAppend+1)
	}
	return op
}

// Liveness and frame reuse share this register operand decoder. The D
// operand can also be a branch target, global index, or source register.
// An unknown layout disables the optimization along the affected path.
func (fn *Function) registerEffects(in Instruction, read func(Reg)) (vm.Writes, bool) {
	if in.Op < vm.Extension && in.Op != vm.Host {
		return in.RegisterEffects(read)
	}
	full := vm.Writes{First: in.D, Full: 1}
	partial := vm.Writes{First: in.D, Partial: 1}
	var none vm.Writes
	switch operandLayout(in.Op) {
	case OpDrain, OpUnwind, opGoexit, OpYield:
		return none, true
	case OpStoreStorage:
		read(in.A)
	case OpLoadStorage, OpGlobalAddr, OpArrayZero:
		return full, true
	case OpBox, OpReadCell, OpFieldAddr, OpReadRef, OpGetField, OpCNeg, OpComplex64, OpMapMake, OpMapIter:
		read(in.A)
		return full, true
	case OpComplex, OpCAdd, OpCSub, OpCMul, OpCDiv, OpInterfaceBox, OpAssert, OpMapGet:
		read(in.A)
		read(in.B)
		return full, true
	case OpNewRecord, OpCopyRecord, OpNilRef, OpArrayRead, OpArrayEdit,
		opLenS, opLenI, opCapI, opNilI, OpNarrow, OpFloat32, OpShiftCount, OpU2F, OpF2U,
		OpIntegerString, OpStringBytes, OpStringRunes, OpBytesString, OpRunesString,
		OpReal, OpImag, OpMapLen:
		read(in.A)
		return partial, true
	case OpInterfaceEqual, OpArrayEqual, OpPointerEqual, opGetI, opAppendI, opMakeI,
		opStringByte, opUDiv, opURem, opUShr, OpULt, opULe, OpCEq, OpCNe:
		read(in.A)
		read(in.B)
		return partial, true
	case OpAssertOK, OpMapGetOK:
		read(in.A)
		read(in.B)
		return vm.Writes{First: in.D, Full: 1, Partial: 1}, true
	case OpWriteCell, OpMapDelete:
		read(in.D)
		read(in.A)
	case OpWriteRef, OpInitField:
		read(in.D)
		read(in.B)
	case opSetI, OpMapSet:
		read(in.D)
		read(in.A)
		read(in.B)
	case OpMapClear, OpCheckReceiver, OpPanic, OpExit:
		read(in.D)
	case OpClosure:
		for _, cap := range fn.Module.code.Funcs[in.A].Captures {
			read(cap.Src)
		}
		return full, true
	case OpReturn:
		for j := range fn.Results {
			read(in.D + Reg(j))
		}
	case OpCall:
		callee := fn.Module.code.Funcs[in.A]
		for j := range callee.Params {
			read(in.B + Reg(j))
		}
		return vm.Writes{First: in.D, Full: len(callee.Results)}, true
	case vm.Host:
		plan := &fn.CallPlans[in.A]
		if plan.Table {
			// A factory wrapper calls the captured adapter with its own parameters.
			read(plan.X)
			for i := range fn.Params {
				read(Reg(i))
			}
			return vm.Writes{First: in.D, Partial: len(fn.Results)}, true
		}
		if c := plan.Boxed; c != nil {
			for _, arg := range c.Args {
				read(arg.Index)
			}
			if c.Spread {
				read(c.Tail)
			}
		} else if plan.In == 2 {
			read(plan.X)
			read(plan.Y)
		} else {
			for j := range plan.In {
				read(plan.X + Reg(j))
			}
		}
		return vm.Writes{First: in.D, Partial: plan.Out}, true
	default:
		return none, false
	}
	return none, true
}

// A fused argument move may be omitted only when every path discards
// its destination before reading it. A partial write is not a kill.
func (fn *Function) DeadAfter(r Reg, start int) bool {
	used := false
	read := func(src Reg) { used = used || src == r }
	return vm.DeadAfter(len(fn.Code), start, func(pc int) (target int, stop, live bool) {
		in := fn.Code[pc]
		w, ok := fn.registerEffects(in, read)
		if !ok || used {
			return -1, true, true
		}
		if r >= w.First && int(r-w.First) < w.Full {
			return -1, true, false
		}
		return in.BranchTarget(pc), noFallthrough(in.Op), false
	})
}

// Reuse the literal window and clear only partial writes and registers
// that might be read before assignment on some path through the function.
func (fn *Function) planReusable() {
	if fn.Size <= 0 || fn.Size > vm.RegisterSetSize || len(fn.Code) == 0 ||
		fn.Memo || fn.Variadic || fn.RangeCell != 0 || fn.MethodWrap || fn.HostWrap {
		return
	}
	// Reuse keeps literals and captured cells in place, and copies fresh
	// arguments before clearing locals. None of those slots may be reset.
	var fixed, reset vm.RegisterSet
	for _, l := range fn.Literals {
		fixed.Add(l.Index)
	}
	for _, c := range fn.Captures {
		fixed.Add(c.Dst)
	}
	initial := fixed
	for i := range fn.Params {
		initial.Add(Reg(i))
	}
	steps := make([]vm.AssignmentStep, len(fn.Code))
	for pc, in := range fn.Code {
		w, ok := fn.registerEffects(in, func(Reg) {})
		width := w.Full + w.Partial
		if !ok || width > 0 && int(w.First)+width > fn.Size {
			return
		}
		for j := range width {
			dst := w.First + Reg(j)
			if fixed.Has(dst) {
				return
			}
			if j >= w.Full {
				reset.Add(dst)
			}
		}
		steps[pc] = vm.AssignmentStep{Target: in.BranchTarget(pc), Stop: noFallthrough(in.Op), Dst: w.First, Width: Reg(width)}
	}
	vm.AnalyzeAssignments(steps, initial)
	for pc, in := range fn.Code {
		s := &steps[pc]
		if s.Reached {
			fn.registerEffects(in, func(r Reg) {
				if !s.In.Has(r) {
					reset.Add(r)
				}
			})
		}
	}
	for i := range fn.Size {
		r := Reg(i)
		if reset.Has(r) && !initial.Has(r) {
			fn.resetRegs = append(fn.resetRegs, r)
		}
	}
	fn.Reusable = true
}
