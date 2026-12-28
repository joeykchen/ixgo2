package engine

import (
	"fmt"
	"reflect"
	"strconv"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// A kind encodes VM storage, not Go type identity. Its numeric values are
// part of the bytecode format. Keep the compiler and the VM in agreement.
type Kind uint32

const (
	Void Kind = iota
	Integer
	Floating
	Boolean
	Text
	Integers
	floats
	UntypedNil
	Tuple
	Callable
	Structure
	// Integer width tests rely on this contiguous range.
	Int8Kind
	Int16Kind
	RuneKind
	Int64Kind
	UintKind
	ByteKind
	Uint16Kind
	Uint32Kind
	Uint64Kind
	UintptrKind
	Float32Kind
	ByteSlice
	RuneSlice
	stringSlice
	AnyKind
	ErrorKind
	Complex64Kind
	Complex128Kind
	PointerKind
	AnySlice
	InterfaceKind
	boolSlice
	int8Slice
	int16Slice
	int64Slice
	uintSlice
	Uint16Slice
	uint32Slice
	uint64Slice
	uintptrSlice
	float32Slice
	ReferenceKind
	ReferenceSlice
	recordSlice
	OpaqueKind
	ReflectValueKind
	interfaceSlice
	errorSlice
	FunctionSlice
	EmptyRecord
	emptySlice
	HostPointer
	complex64Slice
	complex128Slice
	ArrayKind
	ArraySlice
)

func (k Kind) String() string {
	if k.IsChannel() {
		return k.channelDir().String() + " " + k.ChannelElem().String()
	}
	if k.IsArray() {
		return fmt.Sprintf("[%d]%s", k.ArrayLen(), k.ArrayElem())
	}
	if k.IsMap() {
		return "map[" + k.key().String() + "]" + k.Elem().String()
	}
	if k.IsSlice() {
		return "[]" + k.Sequence().Elem.String()
	}
	return [...]string{
		Void: "void", Integer: "int", Floating: "float64", Boolean: "bool", Text: "string",
		UntypedNil: "nil", Tuple: "tuple", Callable: "func", Structure: "struct", EmptyRecord: "struct{}",
		Int8Kind: "int8", Int16Kind: "int16", RuneKind: "rune", Int64Kind: "int64",
		UintKind: "uint", ByteKind: "byte", Uint16Kind: "uint16", Uint32Kind: "uint32",
		Uint64Kind: "uint64", UintptrKind: "uintptr", Float32Kind: "float32",
		AnyKind: "any", ErrorKind: "error", Complex64Kind: "complex64", Complex128Kind: "complex128",
		PointerKind: "pointer", InterfaceKind: "interface", ReferenceKind: "reference", OpaqueKind: "unsafe.Pointer", HostPointer: "host pointer",
		ReflectValueKind: "reflect.Value", ArrayKind: "array",
	}[k]
}

// These containers hold private slots, not native Go values.
func (k Kind) ScriptContainer() bool {
	switch k {
	case OpaqueKind, recordSlice, ArraySlice, ReferenceSlice, interfaceSlice, errorSlice, FunctionSlice:
		return true
	}
	return k.ScriptArray() || k.isScriptMap() || k.ScriptChannel()
}

func (k Kind) ScriptOnly() bool {
	return k == ReflectValueKind || k == Structure || k == PointerKind || k == InterfaceKind || k.ScriptContainer()
}

func (k Kind) IsFloat() bool { return k == Floating || k == Float32Kind }

func (k Kind) IsInteger() bool { return k == Integer || k >= Int8Kind && k <= UintptrKind }

func (k Kind) IsScalar() bool {
	return k == Boolean || k == Text || k.IsInteger() || k.IsFloat() || k.IsComplex()
}

// Numeric widths keep distinct Go kinds at call boundaries,
// but share the same register stacks and core instructions.
func (k Kind) StorageKind() Kind {
	if k.IsInteger() {
		return Integer
	}
	if k == Float32Kind {
		return Floating
	}
	if k == Complex64Kind {
		return Complex128Kind
	}
	return k
}

// Narrow unsigned values already fit in a signed machine word. Full-width
// unsigned values need distinct ordering, division and right shift operations.
func (k Kind) WideUnsigned() bool {
	return k == UintKind || k == Uint64Kind || k == UintptrKind || strconv.IntSize == 32 && k == Uint32Kind
}

func (k Kind) Narrow() bool {
	switch k {
	case Int8Kind, Int16Kind, RuneKind, ByteKind, Uint16Kind, Uint32Kind:
		return true
	}
	return false
}

func narrowInteger(n int, k Kind) int {
	switch k {
	case Int8Kind:
		return int(int8(n))
	case Int16Kind:
		return int(int16(n))
	case RuneKind:
		return int(rune(n))
	case ByteKind:
		return int(byte(n))
	case Uint16Kind:
		return int(uint16(n))
	case Uint32Kind:
		return int(uint32(n))
	}
	panic("invalid narrow width")
}

func (k Kind) IsInterface() bool { return k == AnyKind || k == ErrorKind || k == InterfaceKind }

// Value is a typed argument or result. Slices share storage with the caller.
type Value struct {
	slot Slot
	k    Kind
}

func SlotOf(v Value) Slot { return v.slot }

// Any constructs an empty interface argument, preserving typed nils.
func Any(x any) Value { return interfaceValue(x, AnyKind) }

// Error constructs an error interface argument.
func Error(x error) Value { return interfaceValue(x, ErrorKind) }

func interfaceValue(x any, k Kind) Value { return valueWithSlot(Slot{X: x}, k) }

func sequenceValue[T any](x []T, k Kind) Value {
	return valueWithSlot(Slot{X: x}, k)
}

func valueWithSlot(slot Slot, k Kind) Value { return Value{slot, k} }

func integerValue[T integral](x T, k Kind) Value {
	return valueWithSlot(vm.Integer(int(x)), k)
}

func numberValue[T ~float32 | ~float64](x T, k Kind) Value {
	return valueWithSlot(vm.Number(float64(x)), k)
}

func booleanValue(x bool) Value { return valueWithSlot(vm.Boolean(x), Boolean) }
func textValue(x string) Value  { return valueWithSlot(vm.Str(x), Text) }
func complexValue(z complex128, k Kind) Value {
	return valueWithSlot(vm.Complex(z), k)
}

func Int(x int) Value          { return integerValue(x, Integer) }
func Float32(x float32) Value  { return numberValue(x, Float32Kind) }
func Float(x float64) Value    { return numberValue(x, Floating) }
func Bool(x bool) Value        { return booleanValue(x) }
func String(x string) Value    { return textValue(x) }
func Ints(x []int) Value       { return sequenceValue(x, Integers) }
func Floats(x []float64) Value { return sequenceValue(x, floats) }
func Int8(x int8) Value        { return integerValue(x, Int8Kind) }
func Int16(x int16) Value      { return integerValue(x, Int16Kind) }
func Int64(x int64) Value      { return integerValue(x, Int64Kind) }
func Uint(x uint) Value        { return integerValue(x, UintKind) }
func Uint16(x uint16) Value    { return integerValue(x, Uint16Kind) }
func Uint32(x uint32) Value    { return integerValue(x, Uint32Kind) }
func Uint64(x uint64) Value    { return integerValue(x, Uint64Kind) }
func Uintptr(x uintptr) Value  { return integerValue(x, UintptrKind) }
func Byte(x byte) Value        { return integerValue(x, ByteKind) }
func Rune(x rune) Value        { return integerValue(x, RuneKind) }
func Bytes(x []byte) Value     { return sequenceValue(x, ByteSlice) }
func Runes(x []rune) Value     { return sequenceValue(x, RuneSlice) }
func Anys(x []any) Value       { return sequenceValue(x, AnySlice) }
func Bools(x []bool) Value     { return sequenceValue(x, boolSlice) }
func Strings(x []string) Value { return sequenceValue(x, stringSlice) }

// EmptyStructs wraps a []struct{} header without allocating per-element storage.
func EmptyStructs(x []struct{}) Value { return sequenceValue(x, emptySlice) }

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

func integerOf[T integral](v Value, k Kind) T {
	v.check(k)
	return T(v.slot.I)
}

func sliceValue[T any](v Value, k Kind) []T {
	v.check(k)
	return sliceOf[T](v.slot.X)
}

func floatingOf[T ~float32 | ~float64](v Value, k Kind) T {
	v.check(k)
	return T(v.slot.Float())
}

func booleanOf(v Value) bool {
	v.check(Boolean)
	return v.slot.Bool()
}

func textOf(v Value) string {
	v.check(Text)
	return v.plainSlot().Text()
}

func (v Value) Int() int          { return integerOf[int](v, Integer) }
func (v Value) Float32() float32  { return floatingOf[float32](v, Float32Kind) }
func (v Value) Float() float64    { return floatingOf[float64](v, Floating) }
func (v Value) Bool() bool        { return booleanOf(v) }
func (v Value) Text() string      { return textOf(v) }
func (v Value) Ints() []int       { return sliceValue[int](v, Integers) }
func (v Value) Floats() []float64 { return sliceValue[float64](v, floats) }

func (v Value) Int8() int8        { return integerOf[int8](v, Int8Kind) }
func (v Value) Int16() int16      { return integerOf[int16](v, Int16Kind) }
func (v Value) Int64() int64      { return integerOf[int64](v, Int64Kind) }
func (v Value) Uint() uint        { return integerOf[uint](v, UintKind) }
func (v Value) Uint16() uint16    { return integerOf[uint16](v, Uint16Kind) }
func (v Value) Uint32() uint32    { return integerOf[uint32](v, Uint32Kind) }
func (v Value) Uint64() uint64    { return integerOf[uint64](v, Uint64Kind) }
func (v Value) Uintptr() uintptr  { return integerOf[uintptr](v, UintptrKind) }
func (v Value) Byte() byte        { return integerOf[byte](v, ByteKind) }
func (v Value) Rune() rune        { return integerOf[rune](v, RuneKind) }
func (v Value) Bytes() []byte     { return sliceValue[byte](v, ByteSlice) }
func (v Value) Runes() []rune     { return sliceValue[rune](v, RuneSlice) }
func (v Value) Anys() []any       { return sliceValue[any](v, AnySlice) }
func (v Value) Bools() []bool     { return sliceValue[bool](v, boolSlice) }
func (v Value) Strings() []string { return sliceValue[string](v, stringSlice) }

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
		return v.k.sliceData(v.slot.X)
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

// Named scalars and built-in values share the same register encoding.
func scalarSlot(v reflect.Value) Slot {
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return vm.Integer(int(v.Int()))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return vm.Integer(int(v.Uint()))
	case reflect.Float32, reflect.Float64:
		return vm.Number(v.Float())
	case reflect.Complex64, reflect.Complex128:
		return vm.Complex(v.Complex())
	case reflect.String:
		return vm.Str(v.String())
	case reflect.Bool:
		return vm.Boolean(v.Bool())
	}
	panic(fmt.Sprintf("unexpected scalar type %s", v.Type()))
}

func Complex64(z complex64) Value   { return complexValue(complex128(z), Complex64Kind) }
func Complex128(z complex128) Value { return complexValue(z, Complex128Kind) }

func (v Value) Complex64() complex64 {
	v.check(Complex64Kind)
	s := v.plainSlot()
	return complex64(s.Complex())
}
func (v Value) Complex128() complex128 {
	v.check(Complex128Kind)
	s := v.plainSlot()
	return s.Complex()
}

// Native Go scalar types are needed only at host and image boundaries.
// Derive both indexes from the VM's typed slices.
var (
	scalarKinds [reflect.String + 1]Kind
	scalarViews [ArrayKind + 1]reflect.Type
)

func init() {
	for i := range sequences {
		seq := &sequences[i]
		if seq.Elem.IsScalar() {
			t := reflect.TypeOf(seq.zero).Elem()
			scalarKinds[t.Kind()], scalarViews[seq.Elem] = seq.Elem, t
		}
	}
}

// Arrays and slices share backing storage, including private []Slot data
// that must never be exposed as a native type.
func (k Kind) backingSliceType() reflect.Type { return reflect.TypeOf(k.Sequence().zero) }

func (k Kind) arrayType() reflect.Type {
	return reflect.ArrayOf(k.ArrayLen(), k.backingSliceType().Elem())
}

func (v Value) arraySnapshot() any {
	return reflect.ValueOf(storage.Read(v.slot).X).Convert(v.k.arrayType()).Interface()
}

// NativeType returns the unnamed Go representation. Script-only storage
// has no host type. Named results are resolved at their declaration site.
func (k Kind) NativeType() reflect.Type {
	switch {
	case k.IsScalar():
		return scalarViews[k]
	case k == AnyKind:
		return reflect.TypeFor[any]()
	case k == ErrorKind:
		return reflect.TypeFor[error]()
	case k.IsSlice() && !k.ScriptContainer():
		return k.backingSliceType()
	case k.IsArray() && !k.ScriptArray():
		return k.arrayType()
	case k.ScalarMap():
		return reflect.TypeOf(k.mapLayout().Zero)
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
	v := reflect.ValueOf(raw.X)
	if v.Type() == t {
		return v
	}
	return v.Convert(t)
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
		if typ := k.NativeType(); v.Type() != typ {
			v = v.Convert(typ)
		}
		return Slot{I: int(k), X: v.Interface()}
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
