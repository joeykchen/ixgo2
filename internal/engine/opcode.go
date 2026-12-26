package engine

import (
	"fmt"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/vm"
)

type Reg = uint16

type Slot = vm.Value

type Opcode = vm.ExecOpcode

type Instruction = vm.Instruction

const (
	OpCall       = vm.Call
	OpReturn     = vm.Return
	OpNarrow     = vm.Narrow
	OpFloat32    = vm.Float32
	OpShiftCount = vm.ShiftCount
	OpCopyRecord = vm.CopyRecord
	OpGetField   = vm.GetField
	OpFieldAddr  = vm.FieldAddr
	OpReadRef    = vm.ReadRef
	OpWriteRef   = vm.WriteRef
)

// Remaining scheduler instructions follow the shared instructions.
const (
	OpYield Opcode = vm.Scheduler + iota
	OpSwitchStack
	OpCapturePCs
	OpLookupPC
	OpHeapObject
	OpSetFinalizer
	OpGC
	OpExit
	OpGoexit
	opLenS
	directSliceBase
)

// imagegen assigns the direct slice groups to the range between the
// scheduler and the rest of the extension instructions.
const (
	opUDiv Opcode = directSliceEnd + iota
	opURem
	opUShr
	OpULt
	opULe
	OpU2F
	OpF2U
	OpIntegerString
	opStringByte
	OpStringBytes
	OpStringRunes
	OpBytesString
	OpRunesString
	OpDecodeRune
	OpMapMake
	OpMapGet
	OpMapGetOK
	OpMapSet
	OpMapDelete
	OpMapLen
	OpMapIter
	OpMapNext
	OpMapClear
	OpNilRef
	OpBox
	OpReadCell
	OpWriteCell
	OpClosure
	OpIndirect
	OpNewRecord
	OpInitField
	OpLocalAddr
	OpGlobalAddr
	OpPointerEqual
	OpDefer
	OpDeferIndirect
	OpGo
	OpGoIndirect
	OpDrain
	OpUnwind
	OpPanic
	OpRecover
	OpInterfaceEqual
	OpInterfaceBox
	OpResolveMethod
	OpNativeQuery
	OpHostCallback
	OpReflectCall
	OpDirectCall
	OpAssert
	OpAssertOK
	OpArrayView
	OpArrayAddr
	OpLoadStorage
	OpStoreStorage
	OpArrayZero
	OpArrayEdit
	OpArrayRead
	OpArrayEqual
	OpChanMake
	OpChanSend
	OpChanRecv
	OpChanRecvOK
	OpChanClose
	OpChanLen
	OpChanCap
	OpChanEqual
	OpSelect
	OpRangeOpen
	OpRangeEnter
	OpRangeLeave
	OpRangeClose
	OpComplex
	OpComplex64
	OpReal
	OpImag
	OpCAdd
	OpCSub
	OpCMul
	OpCDiv
	OpCNeg
	OpCEq
	OpCNe
	OpCheckReceiver
	OpBuiltin
	OpGosched
	OpNumGoroutine
	OpAcquire
	OpStack
	// Keep hot runtime-only cases near the core for dense VM dispatch.
	// They have no wire codes and appear only in linked execution plans.
	OpHostChain
	OpClosureCall
	OpMethodCall
	OpGuardCall
	OpDirectHost
	OpMemoCall
	OpMemoReturn
	OpMemoWriteRef
	opInvariantNext
	opMapChunk
	opMapEnd
	opCompareCells
	opReadElementField
	opLocal
	opOutput
	OpSequence // typed sequence operations start here
)

type GlobalOps struct{ Load, Store Opcode }

func UnsignedOp(op Opcode, x, y Reg) (Opcode, Reg, Reg) {
	switch op {
	case vm.IDiv:
		op = opUDiv
	case vm.IRem:
		op = opURem
	case vm.Shr:
		op = opUShr
	case vm.ILt:
		op = OpULt
	case vm.ILe:
		op = opULe
	case vm.IGt:
		return OpULt, y, x
	case vm.IGe:
		return opULe, y, x
	}
	return op, x, y
}

func immediateKind(lo, hi Reg) Kind { return Kind(lo) | Kind(hi)<<16 }

func noFallthrough(op Opcode) bool {
	switch op {
	case vm.Jump, OpReturn, OpExit, OpGoexit, OpUnwind, OpPanic:
		return true
	}
	return false
}

// HasFunctionID reports whether A names a function in the program table.
func HasFunctionID(op Opcode) bool {
	return op == OpCall || op == OpGo || op == OpDefer || op == OpClosure
}

type registerMask uint8

const (
	readD registerMask = 1 << iota
	readA
	readB
)

// fixedOperands describes the extension instructions whose register windows
// need no link-time metadata. Each reads at least one register. D is either a
// source or the first destination, with full writes before partial writes.
// Zero reads leaves the instruction to its specialized decoder.
func fixedOperands(op Opcode) (reads registerMask, full, partial int) {
	if directSliceBase <= op && op < directSliceEnd {
		layout := directOperands[(op-directSliceBase)%seqCount]
		return layout.reads, 0, layout.partial
	}
	switch op {
	case OpArrayView, OpBox, OpReadCell, OpFieldAddr, OpReadRef, OpGetField, OpCNeg, OpComplex64:
		return readA, 1, 0
	case OpComplex, OpCAdd, OpCSub, OpCMul, OpCDiv, OpInterfaceBox, OpAssert, OpMapGet, OpAcquire, OpStack,
		seqBaseRecordSlice + seqGet:
		return readA | readB, 1, 0
	case OpNewRecord, OpCopyRecord, OpNilRef, OpArrayRead, OpArrayEdit,
		opLenS, OpNarrow, OpFloat32, OpShiftCount, OpU2F, OpF2U,
		OpIntegerString, OpStringBytes, OpStringRunes, OpBytesString, OpRunesString,
		OpReal, OpImag, OpMapLen:
		return readA, 0, 1
	case OpInterfaceEqual, OpArrayEqual, OpPointerEqual,
		opStringByte, opUDiv, opURem, opUShr, OpULt, opULe, OpCEq, OpCNe:
		return readA | readB, 0, 1
	case OpAssertOK, OpMapGetOK:
		return readA | readB, 1, 1
	case OpWriteCell, OpMapDelete:
		return readD | readA, 0, 0
	case OpWriteRef, OpInitField:
		return readD | readB, 0, 0
	case OpMapSet:
		return readD | readA | readB, 0, 0
	case OpPanic, OpExit:
		return readD, 0, 0
	}
	return 0, 0, 0
}

// Liveness and frame reuse share this register operand decoder. The D
// operand can also be a branch target, global index, or source register.
// An unknown layout disables the optimization along the affected path.
func (fn *Function) registerEffects(in Instruction, read func(Reg)) (vm.Writes, bool) {
	if in.Op < vm.Extension && in.Op != vm.Host {
		return in.RegisterEffects(read)
	}
	if src, full, partial := fixedOperands(in.Op); src != 0 {
		if src&readD != 0 {
			read(in.D)
		}
		if src&readA != 0 {
			read(in.A)
		}
		if src&readB != 0 {
			read(in.B)
		}
		if full+partial != 0 {
			return vm.Writes{First: in.D, Full: full, Partial: partial}, true
		}
		return vm.Writes{}, true
	}
	full := vm.Writes{First: in.D, Full: 1}
	var none vm.Writes
	switch in.Op {
	case OpBuiltin:
		switch p := fn.Operations[in.A].plan.(type) {
		case *EqualPlan:
			read(p.Left)
			read(p.Right)
			return vm.Writes{First: p.Dst, Partial: 1}, true
		case *SequenceCall:
			if p.Op == "address" {
				read(p.Src)
				read(p.Lo)
				return vm.Writes{First: p.Dst, Full: 1}, true
			}
		}
		return none, false
	case OpDrain, OpUnwind, OpGoexit, OpYield, OpGosched:
		return none, true
	case OpStoreStorage:
		read(in.A)
	case OpLoadStorage, OpGlobalAddr, OpArrayZero, OpNumGoroutine:
		return full, true
	case OpMapMake, OpMapIter:
		read(in.A)
		return full, true
	case OpMapClear, OpCheckReceiver:
		read(in.D)
		if in.Op == OpCheckReceiver && in.A != 0 {
			read(in.A)
		}
	case OpClosure:
		for _, cap := range fn.Module.code.Funcs[in.A].Captures {
			read(cap.Src)
		}
		return full, true
	case OpReturn:
		// A panic-only body may omit the implicit return's result window.
		// Only report registers that exist in the frame.
		for j := range min(len(fn.Results), fn.Size-int(in.D)) {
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

// The wire order is independent of the dispatcher. imagegen uses these
// lists to build both opcode tables and the disassembler's mnemonics.
// A direct<Suffix> entry expands to all sequence verbs in order.
// Add new groups to wireExtra so earlier wire IDs cannot move.
var wireCore = [...]Opcode{
	vm.Move, vm.CopyInt, vm.CopyFloat, vm.CopyBool, vm.Jump, vm.True, vm.False,
	vm.JumpIEq, vm.JumpINe, vm.JumpILt, vm.JumpIGe,
	vm.JumpFEq, vm.JumpFNe, vm.JumpFLt, vm.JumpFNotLt, vm.JumpFLe, vm.JumpFNotLe,
	vm.Next, vm.I2F, vm.F2I, vm.Not, vm.INeg, vm.FNeg, vm.Inv,
	vm.IAdd, vm.ISub, vm.IMul, vm.IDiv, vm.IRem,
	vm.And, vm.Or, vm.Xor, vm.AndNot, vm.Shl, vm.Shr,
	vm.FAdd, vm.FSub, vm.FMul, vm.FDiv,
	vm.IMin, vm.IMax, vm.UMin, vm.UMax, vm.FMin, vm.FMax, vm.SMin, vm.SMax,
	vm.Cat,
	vm.IEq, vm.INe, vm.ILt, vm.ILe, vm.IGt, vm.IGe,
	vm.FEq, vm.FNe, vm.FLt, vm.FLe, vm.FGt, vm.FGe,
	vm.SEq, vm.SNe, vm.SLt, vm.SLe, vm.SGt, vm.SGe,
	vm.BEq, vm.BNe, vm.Zero, vm.Host,
	vm.LoadInt, vm.LoadFloat, vm.LoadBool, vm.StoreInt, vm.StoreFloat, vm.StoreBool,
	vm.Load, vm.Store, vm.IAddImm,
	vm.JumpIEqImm, vm.JumpINeImm, vm.JumpILtImm, vm.JumpIGeImm, vm.NextImm,
	OpCall, OpReturn, OpYield, OpSwitchStack, OpCapturePCs, OpLookupPC,
	OpHeapObject, OpSetFinalizer, OpGC, OpExit, OpGoexit, opLenS,
	directI, directF, directByte, directRune, directBool, directString, directAny,
	OpNarrow, OpFloat32, opUDiv, opURem, opUShr, OpULt,
	opULe, OpShiftCount, OpU2F, OpF2U, OpIntegerString, opStringByte,
	OpStringBytes, OpStringRunes, OpBytesString, OpRunesString, OpDecodeRune,
	OpMapMake, OpMapGet, OpMapGetOK, OpMapSet, OpMapDelete, OpMapLen,
	OpMapIter, OpMapNext, OpMapClear, OpNilRef, OpBox, OpReadCell, OpWriteCell,
	OpClosure, OpIndirect, OpNewRecord, OpCopyRecord,
	OpInitField, OpGetField, OpLocalAddr, OpGlobalAddr, OpFieldAddr,
	OpPointerEqual, OpReadRef, OpWriteRef,
	OpDefer, OpDeferIndirect, OpGo, OpGoIndirect, OpDrain, OpUnwind,
	OpPanic, OpRecover, OpInterfaceEqual, OpInterfaceBox, OpResolveMethod,
	OpNativeQuery, OpHostCallback, OpReflectCall, OpDirectCall, OpAssert, OpAssertOK,
	OpArrayView, OpArrayAddr, OpLoadStorage, OpStoreStorage, OpArrayZero, OpArrayEdit,
	OpArrayRead, OpArrayEqual,
	OpChanMake, OpChanSend, OpChanRecv, OpChanRecvOK, OpChanClose,
	OpChanLen, OpChanCap, OpChanEqual, OpSelect,
	OpRangeOpen, OpRangeEnter, OpRangeLeave, OpRangeClose,
	OpComplex, OpComplex64, OpReal, OpImag,
	OpCAdd, OpCSub, OpCMul, OpCDiv, OpCNeg, OpCEq,
	OpCNe, OpCheckReceiver, OpBuiltin,
}

var wireSlices = [...]Kind{
	int8Slice, int16Slice, int64Slice, uintSlice, Uint16Slice, uint32Slice, uint64Slice, uintptrSlice,
	float32Slice, ReferenceSlice, recordSlice, emptySlice, complex64Slice, complex128Slice, ArraySlice,
}

// Append new instructions after the existing slice groups to preserve their wire IDs.
var wireExtra = [...]Opcode{OpGosched, OpNumGoroutine, OpAcquire, OpStack}

const wireCount = len(execByWire)

// LinkInstruction checks the stored opcode and translates it to the VM instruction set.
func LinkInstruction(in bytecode.Instruction) (Instruction, error) {
	if int(in.Op) >= wireCount {
		return Instruction{}, fmt.Errorf("ixgo2: invalid bytecode opcode %d", in.Op)
	}
	return Instruction{Op: execByWire[in.Op], D: in.D, A: in.A, B: in.B}, nil
}

// DescribeOpcode resolves an instruction without linking the program.
func DescribeOpcode(op bytecode.WireOpcode) (Opcode, string) {
	if int(op) >= wireCount {
		return vm.Invalid, ""
	}
	return execByWire[op], opcodeNames[op]
}

// The generated inverse is one-based to distinguish Move from a missing mapping.
func saveInstruction(in Instruction) (bytecode.Instruction, error) {
	if int(in.Op) >= len(wireByExec) || wireByExec[in.Op] == 0 {
		return bytecode.Instruction{}, fmt.Errorf("ixgo2: cannot save execution opcode %d", in.Op)
	}
	return bytecode.Instruction{Op: wireByExec[in.Op] - 1, D: in.D, A: in.A, B: in.B}, nil
}
