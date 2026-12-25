package vm

import "math"

// Word stores a statically typed integer, float64 or boolean. No Go pointer
// or dynamic type tag is stored in a scalar frame.
type Word uint64

func IntWord(x int) Word       { return Word(x) }
func FloatWord(x float64) Word { return Word(math.Float64bits(x)) }
func BoolWord(x bool) Word {
	if x {
		return 1
	}
	return 0
}

func (w Word) Int() int       { return int(w) }
func (w Word) Float() float64 { return math.Float64frombits(uint64(w)) }
func (w Word) Bool() bool     { return w != 0 }

// Both projected leaves and ordinary frames round before the next instruction.
func (op ExecOpcode) floatWord(a, b Word) Word {
	x, y := a.Float(), b.Float()
	switch op {
	case FMul:
		return FloatWord(x * y)
	case FAdd:
		return FloatWord(x + y)
	case FSub:
		return FloatWord(x - y)
	case FDiv:
		return FloatWord(x / y)
	default:
		panic("invalid float operation")
	}
}

// WordCall binds a concrete numeric operation or a register adapter.
// Its zero value marks a host that needs a mixed frame.
type WordCall struct{ target any }

type WordAdapter = func(r []Word, d, x, y uint16)

func BindWord[F WordAdapter | func(int, int) int | func(float64, float64) float64](fn F) WordCall {
	return WordCall{target: fn}
}

func (c WordCall) Valid() bool { return c.target != nil }

// Scalar reports whether the instruction touches only typed primitive
// registers. Host is also conditional on a scalar adapter at its call site.
func (op ExecOpcode) Scalar() bool {
	switch op {
	case CopyInt, CopyFloat, CopyBool, Jump, True, False,
		JumpIEqImm, JumpINeImm, JumpILtImm, JumpIGeImm, NextImm,
		JumpIEq, JumpINe, JumpILt, JumpIGe, JumpFEq, JumpFNe, JumpFLt, JumpFNotLt, JumpFLe, JumpFNotLe,
		Next, I2F, F2I, Not, INeg, FNeg, Inv, IAddImm,
		IAdd, ISub, IMul, IDiv, IRem, And, Or, Xor, AndNot, Shl, Shr,
		IMin, IMax, UMin, UMax, FMin, FMax,
		FAdd, FSub, FMul, FDiv, IEq, INe, ILt, ILe, IGt, IGe, FEq, FNe, FLt, FLe, FGt, FGe,
		BEq, BNe, Zero, Host, LoadInt, LoadFloat, LoadBool, StoreInt, StoreFloat, StoreBool:
		return true
	}
	return false
}
