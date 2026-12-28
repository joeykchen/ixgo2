// Package vm implements the register instructions shared by Go and XGo.
// The compiler resolves types and lowers control flow. The scheduler owns call frames.
package vm

// ExecOpcode numbers for portable instructions are part of the image format.
type ExecOpcode uint16

// Instruction uses an eight-byte representation. D is the destination or
// absolute branch target. A and B are input registers or immediate indexes.
type Instruction struct {
	Op      ExecOpcode
	D, A, B uint16
}

// Immediate decodes the signed B operand of arithmetic, comparison and loop instructions.
func Immediate(b uint16) int { return int(int16(b)) }

// IsCopy reports whether op moves a register or copies a typed scalar.
func (op ExecOpcode) IsCopy() bool { return Move <= op && op <= CopyBool }
func (op ExecOpcode) isLoop() bool { return op == NextImm || op == Next }

const (
	Invalid ExecOpcode = iota
	Move
	CopyInt
	CopyFloat
	CopyBool
	Jump
	True
	False
	// Keep the immediate comparisons in the same order as JumpIEq through JumpIGe.
	JumpIEqImm
	JumpINeImm
	JumpILtImm
	JumpIGeImm
	JumpIEq
	JumpINe
	JumpILt
	JumpIGe
	JumpFEq
	JumpFNe
	JumpFLt
	JumpFNotLt
	JumpFLe
	JumpFNotLe
	NextImm
	Next
	I2F
	F2I
	Not
	INeg
	FNeg
	Inv
	IAddImm // D = A + int(int16(B))
	IAdd
	ISub
	IMul
	IDiv
	IRem
	And
	Or
	Xor
	AndNot
	Shl
	Shr
	FAdd
	FSub
	FMul
	FDiv
	IMin
	IMax
	UMin
	UMax
	FMin
	FMax
	SMin
	SMax
	Cat
	IEq
	INe
	ILt
	ILe
	IGt
	IGe
	FEq
	FNe
	FLt
	FLe
	FGt
	FGe
	SEq
	SNe
	SLt
	SLe
	SGt
	SGe
	BEq
	BNe
	Zero
	Host
	LoadInt
	LoadFloat
	LoadBool
	StoreInt
	StoreFloat
	StoreBool
	Load
	Store
	// The scheduler handles instructions from Extension onward.
	Extension
)

// Shared frame and storage instructions are dispatched by the scheduler.
// Static analyses use these names without depending on the root package.
const (
	Call ExecOpcode = Extension + iota
	Return
	Narrow
	Float32
	ShiftCount
	CopyRecord
	GetField
	FieldAddr
	ReadRef
	WriteRef
	Scheduler
)

// PlanCopies marks adjacent copies that overwrite a destination or copy the
// value directly back into its source. Encode the net source (one-based)
// in the otherwise unused B operand. Keep both instructions addressable
// for jumps, observers and budget cuts, and rebuild hints on image load.
func PlanCopies(code []Instruction) {
	for pc := range code {
		in := &code[pc]
		if in.Op.IsCopy() {
			in.B = 0
			if pc+1 >= len(code) || code[pc+1].Op != in.Op {
				continue
			}
			next := code[pc+1]
			switch {
			case next.D == in.D && next.A != in.D:
				in.B = next.A + 1
			case next.D == in.A && next.A == in.D:
				in.B = in.A + 1
			}
		}
	}
}

// Image validation and register analysis share the index space of each
// operand. D always indexes something for ordinary VM instructions.
type operand uint8

const (
	noIndex operand = iota // unused field
	immediate
	register
	global
	target
)

func (op ExecOpcode) operands() (d, a, b operand) {
	switch op {
	case Jump:
		return target, noIndex, noIndex
	case JumpIEqImm, JumpINeImm, JumpILtImm, JumpIGeImm, NextImm:
		return target, register, immediate
	case IAddImm:
		return register, register, immediate
	case True, False:
		return target, register, noIndex
	case LoadInt, LoadFloat, LoadBool, Load:
		return register, global, noIndex
	case StoreInt, StoreFloat, StoreBool, Store:
		return global, register, noIndex
	case Zero:
		return register, noIndex, noIndex
	case Move, CopyInt, CopyFloat, CopyBool, I2F, F2I, Not, INeg, FNeg, Inv:
		return register, register, noIndex
	}
	switch {
	case op >= JumpIEq && op <= Next:
		return target, register, register
	case op >= IAdd && op <= BNe:
		return register, register, register
	}
	return 0, 0, 0
}

// HasRegisterB reports whether B is a plain register index. A fused copy
// stores a one-based hint in B and is handled separately by RegisterEffects.
func (op ExecOpcode) HasRegisterB() bool {
	_, _, b := op.operands()
	return b == register
}

// HasImmediate reports whether B carries a signed literal.
func (op ExecOpcode) HasImmediate() bool {
	_, _, b := op.operands()
	return b == immediate
}

func operandLimit(kind operand, size, globals, codeLen int) int {
	switch kind {
	case register:
		return size
	case global:
		return globals
	case target:
		return codeLen
	default:
		return 1 << 16
	}
}

// ValidOperands checks operands described by the VM alone. Host calls and
// extension instructions require the linker's tables.
func (in Instruction) ValidOperands(size, globals, codeLen int) bool {
	d, a, b := in.Op.operands()
	return d != noIndex &&
		int(in.D) < operandLimit(d, size, globals, codeLen) &&
		int(in.A) < operandLimit(a, size, globals, codeLen) &&
		int(in.B) < operandLimit(b, size, globals, codeLen)
}
