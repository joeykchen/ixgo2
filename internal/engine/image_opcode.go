package engine

import (
	"fmt"

	"github.com/goplus/ixgo2/internal/bytecode"
	"github.com/goplus/ixgo2/internal/vm"
)

// The v1 file order is independent of the dispatcher. imagegen uses these
// lists to build both opcode tables and the disassembler's mnemonics.
// After the core instructions each slice kind has one group of operations.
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
	OpHeapObject, OpSetFinalizer, OpGC, OpExit, opGoexit, opLenS,
	opLenI, opCapI, opMakeI, opGetI, opSetI, opNilI, opAppendI,
	opLenF, opCapF, opMakeF, opGetF, opSetF, opNilF, opAppendF,
	opLenByte, opCapByte, opMakeByte, opGetByte, opSetByte, opNilByte, opAppendByte,
	opLenRune, opCapRune, opMakeRune, opGetRune, opSetRune, opNilRune, opAppendRune,
	opLenBool, opCapBool, opMakeBool, opGetBool, opSetBool, opNilBool, opAppendBool,
	opLenString, opCapString, opMakeString, opGetString, opSetString, opNilString, opAppendString,
	opLenAny, opCapAny, opMakeAny, opGetAny, opSetAny, opNilAny, opAppendAny,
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

var wireVerbs = [...]Opcode{seqLen, seqCap, seqMake, seqGet, seqSet, seqNil, seqAppend}

const wireCount = len(wireCore) + len(wireSlices)*len(wireVerbs)

func linkInstruction(in bytecode.Instruction) (Instruction, error) {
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
