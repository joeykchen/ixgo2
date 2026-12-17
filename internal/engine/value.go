package engine

import (
	"fmt"
	"math"
	"reflect"
	"strconv"

	"github.com/goplus/ixgo2/internal/vm"
)

// Value is a typed argument or result. Slices share storage with the caller.
type Value struct {
	slot Slot
	k    Kind
}

func Int(x int) Value          { return Value{vm.Integer(x), Integer} }
func Float32(x float32) Value  { return Value{vm.Number(float64(x)), Float32Kind} }
func Float(x float64) Value    { return Value{vm.Number(x), Floating} }
func Bool(x bool) Value        { return Value{vm.Boolean(x), Boolean} }
func String(x string) Value    { return Value{vm.Str(x), Text} }
func Ints(x []int) Value       { return Value{Slot{X: x}, Integers} }
func Floats(x []float64) Value { return Value{Slot{X: x}, floats} }
func Int8(x int8) Value        { return Value{vm.Integer(int(x)), Int8Kind} }
func Int16(x int16) Value      { return Value{vm.Integer(int(x)), Int16Kind} }
func Int64(x int64) Value      { return Value{vm.Integer(int(x)), Int64Kind} }
func Uint(x uint) Value        { return Value{vm.Integer(int(x)), UintKind} }
func Uint16(x uint16) Value    { return Value{vm.Integer(int(x)), Uint16Kind} }
func Uint32(x uint32) Value    { return Value{vm.Integer(int(x)), Uint32Kind} }
func Uint64(x uint64) Value    { return Value{vm.Integer(int(x)), Uint64Kind} }
func Uintptr(x uintptr) Value  { return Value{vm.Integer(int(x)), UintptrKind} }
func Byte(x byte) Value        { return Value{vm.Integer(int(x)), ByteKind} }
func Rune(x rune) Value        { return Value{vm.Integer(int(x)), RuneKind} }
func Bytes(x []byte) Value     { return Value{Slot{X: x}, ByteSlice} }
func Runes(x []rune) Value     { return Value{Slot{X: x}, RuneSlice} }
func Anys(x []any) Value       { return Value{Slot{X: x}, AnySlice} }
func Bools(x []bool) Value     { return Value{Slot{X: x}, boolSlice} }
func Strings(x []string) Value { return Value{Slot{X: x}, stringSlice} }

// EmptyStructs wraps a []struct{} header without allocating per-element storage.
func EmptyStructs(x []struct{}) Value { return Value{Slot{X: x}, emptySlice} }

func (v Value) Type() string {
	if t, ok := v.slot.X.(*NativeBinding); ok {
		return t.Typ.String()
	}
	if v.k == HostPointer {
		return reflect.TypeOf(v.slot.X).String()
	}
	return v.k.String()
}

func (v Value) check(k Kind) {
	if v.k != k {
		panic(fmt.Sprintf("ixgo2: got %s, expected %s", v.k, k))
	}
}
func (v Value) Int() int          { v.check(Integer); return v.slot.I }
func (v Value) Float32() float32  { v.check(Float32Kind); return float32(v.slot.F) }
func (v Value) Float() float64    { v.check(Floating); return v.slot.F }
func (v Value) Bool() bool        { v.check(Boolean); return v.slot.B }
func (v Value) Text() string      { v.check(Text); return v.slot.Text }
func (v Value) Ints() []int       { v.check(Integers); return sliceOf[int](v.slot.X) }
func (v Value) Floats() []float64 { v.check(floats); return sliceOf[float64](v.slot.X) }

func (v Value) Int8() int8        { v.check(Int8Kind); return int8(v.slot.I) }
func (v Value) Int16() int16      { v.check(Int16Kind); return int16(v.slot.I) }
func (v Value) Int64() int64      { v.check(Int64Kind); return int64(v.slot.I) }
func (v Value) Uint() uint        { v.check(UintKind); return uint(v.slot.I) }
func (v Value) Uint16() uint16    { v.check(Uint16Kind); return uint16(v.slot.I) }
func (v Value) Uint32() uint32    { v.check(Uint32Kind); return uint32(v.slot.I) }
func (v Value) Uint64() uint64    { v.check(Uint64Kind); return uint64(v.slot.I) }
func (v Value) Uintptr() uintptr  { v.check(UintptrKind); return uintptr(v.slot.I) }
func (v Value) Byte() byte        { v.check(ByteKind); return byte(v.slot.I) }
func (v Value) Rune() rune        { v.check(RuneKind); return rune(v.slot.I) }
func (v Value) Bytes() []byte     { v.check(ByteSlice); return sliceOf[byte](v.slot.X) }
func (v Value) Runes() []rune     { v.check(RuneSlice); return sliceOf[rune](v.slot.X) }
func (v Value) Anys() []any       { v.check(AnySlice); return sliceOf[any](v.slot.X) }
func (v Value) Bools() []bool     { v.check(boolSlice); return sliceOf[bool](v.slot.X) }
func (v Value) Strings() []string { v.check(stringSlice); return sliceOf[string](v.slot.X) }

// Func returns a bound script function, or nil for a nil function value.
func (v Value) Func() *Func {
	v.check(Callable)
	f, _ := v.slot.X.(*Func)
	return f
}

// Results returns all values from a completed invocation in source order.
// A void invocation has no results.
func (v Value) Results() []Value {
	switch v.k {
	case Void:
		return nil
	case Tuple:
		return v.slot.X.([]Value)
	default:
		return []Value{v}
	}
}

// Interface copies arrays and maps. Slices share their backing arrays.
func (v Value) Interface() any {
	if t, ok := v.slot.X.(*NativeBinding); ok {
		return t.convert(v.plainSlot(), v.k)
	}
	if box, ok := v.slot.X.(*scriptBox); ok && v.k == AnyKind && box.initialized() && box.owner != nil {
		if t := box.owner.boxBinding(box); t != nil {
			return t.convert(box.value, box.typ.Kind)
		}
	}
	return v.underlyingValue()
}

func (v Value) underlyingValue() any {
	switch v.k {
	case Integer:
		return v.Int()
	case Complex64Kind:
		return v.Complex64()
	case Complex128Kind:
		return v.Complex128()
	case Float32Kind:
		return v.Float32()
	case Floating:
		return v.Float()
	case Boolean:
		return v.Bool()
	case Text:
		return v.Text()
	case Int8Kind:
		return v.Int8()
	case Int16Kind:
		return v.Int16()
	case Int64Kind:
		return v.Int64()
	case UintKind:
		return v.Uint()
	case Uint16Kind:
		return v.Uint16()
	case Uint32Kind:
		return v.Uint32()
	case Uint64Kind:
		return v.Uint64()
	case UintptrKind:
		return v.Uintptr()
	case ByteKind:
		return v.Byte()
	case RuneKind:
		return v.Rune()
	case Callable, AnyKind, ErrorKind, InterfaceKind, HostPointer:
		return v.slot.X
	case Tuple:
		values := v.Results()
		out := make([]any, len(values))
		for i, v := range values {
			out[i] = v.Interface()
		}
		return out
	}
	if v.k.IsSlice() {
		if v.slot.X != nil {
			return v.slot.X
		}
		return v.k.Sequence().zero
	}
	if v.k.IsChannel() {
		return v.channelValue()
	}
	if v.k.IsArray() {
		return v.arraySnapshot()
	}
	if v.k.IsMap() {
		return v.mapSnapshot()
	}
	return nil
}

func (k Kind) IsComplex() bool { return k == Complex64Kind || k == Complex128Kind }

// Keep the real component in F and the imaginary bits in I. This lets both
// widths share the normal register layout without boxing arithmetic results
// on 64-bit targets, including js/wasm.
func ComplexSlot(z complex128) Slot {
	if strconv.IntSize == 32 {
		return Slot{F: real(z), X: imag(z)}
	}
	return Slot{F: real(z), I: int(math.Float64bits(imag(z)))}
}

func readComplex(v *Slot) complex128 {
	if strconv.IntSize == 32 {
		y, _ := v.X.(float64)
		return complex(v.F, y)
	}
	return complex(v.F, math.Float64frombits(uint64(v.I)))
}

func Complex64(z complex64) Value   { return Value{ComplexSlot(complex128(z)), Complex64Kind} }
func Complex128(z complex128) Value { return Value{ComplexSlot(z), Complex128Kind} }

func (v Value) Complex64() complex64 {
	v.check(Complex64Kind)
	s := v.plainSlot()
	return complex64(readComplex(&s))
}
func (v Value) Complex128() complex128 {
	v.check(Complex128Kind)
	s := v.plainSlot()
	return readComplex(&s)
}

// nativeType returns the unnamed Go representation. Script-only storage
// has no host type. Named results are resolved at their declaration site.
func (k Kind) NativeType() reflect.Type {
	switch {
	case k.IsScalar():
		return arrayTypes[k].elem
	case k == AnyKind:
		return reflect.TypeFor[any]()
	case k == ErrorKind:
		return reflect.TypeFor[error]()
	case k.IsSlice() && !k.ScriptContainer():
		return reflect.TypeOf(k.Sequence().zero)
	case k.IsArray() && !k.ScriptArray():
		return k.arrayType()
	case k.IsMap() && k.ScalarMap():
		return reflect.MapOf(k.key().NativeType(), k.Elem().NativeType())
	case k.IsChannel() && !k.ScriptChannel():
		return reflect.TypeOf(Value{k: k}.channelValue())
	}
	return nil
}

func reflectAny(x any) reflect.Value {
	if x == nil {
		return reflect.Zero(reflect.TypeFor[any]())
	}
	return reflect.ValueOf(x)
}

// Boxing keeps map identity. Only an explicit Value.Interface takes a snapshot.
func (v Value) boxed() any {
	if v.k.IsMap() {
		return nativeMap(v.slot, v.k.NativeType()).Interface()
	}
	return v.Interface()
}

func (v Value) reflectValue(t reflect.Type) reflect.Value {
	if v.k.IsMap() {
		return nativeMap(v.slot, t)
	}
	x := v.Interface()
	if x == nil {
		return reflect.Zero(t)
	}
	vv := reflect.ValueOf(x)
	if v.k.IsScalar() && vv.Type() != t {
		return vv.Convert(t)
	}
	return vv
}

// The VM and host map types share a table, including a typed nil.
func nativeMap(raw Slot, t reflect.Type) reflect.Value {
	if raw.X == nil {
		return reflect.Zero(t)
	}
	return reflect.ValueOf(raw.X).Convert(t)
}

func nativeSlot(v reflect.Value, k Kind) Slot {
	switch {
	case k.IsChannel():
		if v.IsNil() {
			return Slot{}
		}
		return Slot{X: v.Interface()}
	case k.IsMap():
		if v.IsNil() {
			return Slot{}
		}
		return Slot{I: int(k), X: v.Convert(k.mapLayout().typ).Interface()}
	case k.IsArray():
		a := k.zeroArray()
		reflect.Copy(reflect.ValueOf(a), v)
		return Slot{X: a}
	case k.IsSlice(), k.IsInterface():
		return Slot{X: v.Interface()}
	default:
		return scalarSlot(v)
	}
}

func UnboxConstant(s Slot, k Kind) any { return Value{s, k}.underlyingValue() }
