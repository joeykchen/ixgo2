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

// WordCall binds a concrete numeric operation or a register adapter.
// Its zero value marks a host that needs a mixed frame.
type WordCall struct{ target any }

type WordAdapter = func(r []Word, d, x, y uint16)

func BindWord[F WordAdapter | func(int, int) int | func(float64, float64) float64](fn F) WordCall {
	return WordCall{target: fn}
}

func (c WordCall) Valid() bool { return c.target != nil }

// scalarValue accepts straight-line word operations that cannot fault.
func (op ExecOpcode) scalarValue() bool {
	switch op {
	case CopyInt, CopyFloat, CopyBool, I2F, F2I, Not, INeg, FNeg, Inv, Zero:
		return true
	}
	return op.LeafOperand() != 0
}

// LocalValue also accepts tagged moves and string operations that do not
// allocate. A projected expression cannot jump, suspend or raise a fault.
func (op ExecOpcode) LocalValue() bool {
	switch op {
	case Move, SMin, SMax, SEq, SNe, SLt, SLe, SGt, SGe:
		return true
	}
	return op.scalarValue()
}

// ScalarRegisters includes branches and potentially faulting arithmetic.
// Only the current frame's registers can be read or written.
func (op ExecOpcode) ScalarRegisters() bool {
	switch op {
	case IDiv, IRem, Shl, Shr:
		return true
	}
	return op.scalarValue() || op.IsJump()
}

// Scalar reports whether a word frame can execute op. Host additionally
// requires a scalar adapter at the call site.
func (op ExecOpcode) Scalar() bool {
	switch op {
	case Host, LoadInt, LoadFloat, LoadBool, StoreInt, StoreFloat, StoreBool:
		return true
	}
	return op.ScalarRegisters()
}
