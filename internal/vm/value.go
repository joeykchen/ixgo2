package vm

import (
	"math"
	"strconv"
	"unsafe"
)

type Kind uint8

const (
	IntKind     Kind = 1
	FloatKind   Kind = 4
	TextKind    Kind = 5
	BoolKind    Kind = 6
	ComplexKind Kind = 7

	boolBit = 1 << 8

	// A 32-bit integer holds only the low half of a float64.
	floatHighMask = ^uint64(math.MaxUint)
)

// Value has one GC-visible payload and two words. Scalars use I for the
// number and data for its tag. Text and complex values use their own
// payload types, leaving data free for a length or second component.
type Value struct {
	X    any
	I    int
	data uint64
}

type textData *byte
type complexData struct{}

func (v Value) Kind() Kind {
	switch v.X.(type) {
	case textData:
		return TextKind
	case complexData:
		return ComplexKind
	}
	return Kind(v.data)
}

func Tagged(k Kind, x any) Value { return Value{X: x, data: uint64(k)} }

func Integer(i int) Value { return Value{data: uint64(IntKind), I: i} }

func Number(f float64) Value {
	bits := math.Float64bits(f)
	return Value{data: uint64(FloatKind) | bits&floatHighMask, I: int(bits)}
}

func (v Value) Float() float64 {
	return math.Float64frombits(uint64(uint(v.I)) | v.data&floatHighMask)
}

func Boolean(b bool) Value {
	v := Value{data: uint64(BoolKind)}
	if b {
		v.data |= boolBit
	}
	return v
}

func (v Value) Bool() bool { return v.data&boolBit != 0 }

func Complex(z complex128) Value {
	if strconv.IntSize == 32 {
		return Tagged(ComplexKind, z)
	}
	return Value{X: complexData{}, I: int(math.Float64bits(real(z))), data: math.Float64bits(imag(z))}
}

func (v Value) Complex() complex128 {
	if strconv.IntSize == 32 {
		z, _ := v.X.(complex128)
		return z
	}
	return complex(math.Float64frombits(uint64(v.I)), math.Float64frombits(v.data))
}

// Keep the immutable string's data pointer visible to the GC. Neither
// operation converts pointers to integers or inspects interface layout.
func Str(s string) Value {
	if s == "" {
		return Tagged(TextKind, nil)
	}
	return Value{X: textData(unsafe.StringData(s)), data: uint64(len(s))}
}

// TextView retains the original storage of a script unsafe.String value.
type TextView struct {
	Text   string
	Origin Value
}

func (v Value) Text() string {
	switch x := v.X.(type) {
	case textData:
		return unsafe.String((*byte)(x), int(v.data))
	case *TextView:
		return x.Text
	}
	return ""
}

func (v *Value) PutInt(x int) {
	if v.X != nil {
		v.X = nil
	}
	v.I, v.data = x, uint64(IntKind)
}
func (v *Value) PutBool(x bool)     { *v = Boolean(x) }
func (v *Value) PutFloat(x float64) { *v = Number(x) }
func (v *Value) PutText(x string)   { *v = Str(x) }
