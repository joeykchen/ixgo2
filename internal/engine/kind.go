package engine

import (
	"fmt"
	"reflect"
	"strconv"

	"github.com/goplus/ixgo2/internal/vm"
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
		return [...]string{"chan ", "chan<- ", "<-chan "}[(k-channelBase)%3] + k.ChannelElem().String()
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

func MinmaxOp(k Kind, small bool) Opcode {
	lo, hi := vm.IMin, vm.IMax
	switch {
	case k.IsFloat():
		lo, hi = vm.FMin, vm.FMax
	case k == Text:
		lo, hi = vm.SMin, vm.SMax
	case k.WideUnsigned():
		lo, hi = vm.UMin, vm.UMax
	}
	if small {
		return lo
	}
	return hi
}

// Any constructs an empty interface argument, preserving typed nils.
func Any(x any) Value { return Value{Slot{X: x}, AnyKind} }

// Error constructs an error interface argument.
func Error(x error) Value { return Value{Slot{X: x}, ErrorKind} }

func (k Kind) IsInterface() bool { return k == AnyKind || k == ErrorKind || k == InterfaceKind }

// A type test or a read-only field projection can inspect a boxed record
// without cloning the payload or constructing a zero record on failure.
func (i *Instance) matchRecord(x any, t *DynamicType) (*scriptBox, bool) {
	if v, ok := x.(*scriptBox); ok {
		return v, v.owner == i && v.typ.ID == t.ID
	}
	if s := i.program.code.Exports; s != nil && len(s.Native) != 0 {
		v, ok := i.boxNative(x).(*scriptBox)
		return v, ok && v.owner == i && v.typ.ID == t.ID
	}
	return nil, false
}

func assertValue(x any, k Kind) (Slot, bool) {
	switch k {
	case AnyKind:
		return Slot{X: x}, x != nil
	case ErrorKind:
		err, ok := x.(error)
		return Slot{X: err}, ok
	}
	if x == nil || reflect.TypeOf(x) != k.NativeType() {
		return k.ZeroSlot(nil), false
	}
	return nativeSlot(reflect.ValueOf(x), k), true
}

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
		return ComplexSlot(v.Complex())
	case reflect.String:
		return vm.Str(v.String())
	case reflect.Bool:
		return vm.Boolean(v.Bool())
	}
	panic(fmt.Sprintf("unexpected scalar type %s", v.Type()))
}
