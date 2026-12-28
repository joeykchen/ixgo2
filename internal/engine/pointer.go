package engine

import (
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Scalar is a built-in Go value that can be shared with a script by address.
type Scalar interface {
	integral | bool | string | float32 | float64 | complex64 | complex128
}

// Pointer passes a native scalar by address. The script may retain the
// address after the call returns. Serialize access with the instance.
func Pointer[T Scalar](x *T) Value { return pointerArgument(x) }

// AnyPointer shares an *any with a script under the same rules as Pointer.
func AnyPointer(x *any) Value { return pointerArgument(x) }

func pointerArgument(x any) Value { return Value{Slot{X: x}, HostPointer} }

// Only built-in scalars and any can share a Go pointer. The nil pointer
// comes from the same layout as a slice of the element type.
func (k Kind) pointerElement() bool { return k.IsScalar() || k == AnyKind }

func (k Kind) nilPointer() any {
	if k.pointerElement() {
		return arrayTypes[k].nilPointer
	}
	return nil
}

// Register addresses have a nil owner and a negative offset.
func nilAddress(addr Slot) bool { return addr.X == nil && addr.I == 0 }

type nilPointerError struct{}

func (nilPointerError) Error() string {
	return "runtime error: invalid memory address or nil pointer dereference"
}

func (nilPointerError) RuntimeError() {}

// Resolve exact built-in pointers without treating a defined pointer
// or a pointer to a defined type as a native scalar.
func scalarPointer(v any) (Kind, bool) {
	switch p := v.(type) {
	case *int:
		return Integer, p == nil
	case *byte:
		return ByteKind, p == nil
	case *float64:
		return Floating, p == nil
	case *string:
		return Text, p == nil
	case *bool:
		return Boolean, p == nil
	case *int32:
		return RuneKind, p == nil
	case *any:
		return AnyKind, p == nil
	case *int8:
		return Int8Kind, p == nil
	case *int16:
		return Int16Kind, p == nil
	case *int64:
		return Int64Kind, p == nil
	case *uint:
		return UintKind, p == nil
	case *uint16:
		return Uint16Kind, p == nil
	case *uint32:
		return Uint32Kind, p == nil
	case *uint64:
		return Uint64Kind, p == nil
	case *uintptr:
		return UintptrKind, p == nil
	case *float32:
		return Float32Kind, p == nil
	case *complex64:
		return Complex64Kind, p == nil
	case *complex128:
		return Complex128Kind, p == nil
	}
	return Void, false
}

func (k Kind) matchesPointer(v any) bool {
	elem, _ := scalarPointer(v)
	return k != Void && k == elem
}

func nilHostPointer(v any) bool {
	_, nilPtr := scalarPointer(v)
	return nilPtr
}

// Keep nested paths comparable without tying addresses to an old backing
// record. Assigning a replacement to an ancestor preserves field identity.
type fieldOwner struct {
	root   any
	offset int
}

// Nested fields keep the path from the owning cell even after assignment.
func fieldAddress(base Slot, index int) Slot {
	owner := base.X
	if r, ok := owner.(recordWrapper); ok {
		return Slot{X: r.root, I: r.offset}
	}
	// Host records have flat, exported scalar fields. Their addresses
	// must match independently returned Go pointers, including weak keys.
	if r, ok := owner.(*nativeRecord); ok {
		return Slot{X: r.ptr.Elem().Field(index).Addr().Interface()}
	}
	if base.I != 0 {
		owner = fieldOwner{owner, base.I}
	}
	return Slot{X: owner, I: index + 1}
}

func resolvePointer(regs []Slot, root any, offset int) *Slot {
	if offset < 0 {
		return &regs[-offset-1]
	}
	var p *Slot
	switch owner := root.(type) {
	case *Slot:
		p = owner
	case *heapObject:
		p = &owner.cell
	case *nativeRecord:
		p = &owner.cell
	case recordWrapper:
		p = &Slot{X: Fields{*resolvePointer(regs, owner.root, owner.offset)}}
	case fieldOwner:
		p = resolvePointer(regs, owner.root, owner.offset)
	}
	return storage.FieldCell(p, offset)
}

func (f *Func) location(addr Slot, field Reg) *Slot {
	return storage.FieldCell(resolvePointer(f.state.Regs, addr.X, addr.I), int(field))
}

func (f *Func) loadRef(dst, addr *Slot, field Reg) {
	cell := storage.ScriptCell(addr, field)
	if p := borrowCell(cell); p != nil {
		*dst = *p
	} else {
		f.loadIndirect(dst, addr, field, cell)
	}
}

// A failed borrow can still denote a live script view. Reuse the resolved
// cell so neither the VM nor a host argument has to walk the fields again.
func (f *Func) loadIndirect(dst, addr *Slot, field Reg, cell *Slot) {
	if cell != nil {
		storage.Load(dst, cell)
	} else {
		*dst = f.readRef(*addr, field)
	}
}

func (f *Func) readRef(addr Slot, field Reg) Slot {
	switch p := addr.X.(type) {
	case projectedPointer:
		return f.readRef(p.cell(), field)
	case *struct{}:
		return Slot{X: Fields{}}
	case *any:
		return Slot{X: *p}
	case *float64:
		return vm.Number(*p)
	case *int:
		return Slot{I: *p}
	case *string:
		return vm.Str(*p)
	case *byte:
		return Slot{I: int(*p)}
	case *bool:
		return vm.Boolean(*p)
	case *float32:
		return vm.Number(float64(*p))
	case *complex64:
		return vm.Complex(complex128(*p))
	case *complex128:
		return vm.Complex(*p)
	case *int8:
		return Slot{I: int(*p)}
	case *int16:
		return Slot{I: int(*p)}
	case *int32:
		return Slot{I: int(*p)}
	case *int64:
		return Slot{I: int(*p)}
	case *uint:
		return Slot{I: int(*p)}
	case *uint16:
		return Slot{I: int(*p)}
	case *uint32:
		return Slot{I: int(*p)}
	case *uint64:
		return Slot{I: int(*p)}
	case *uintptr:
		return Slot{I: int(*p)}
	default:
		return storage.Read(*f.location(addr, field))
	}
}

func (f *Func) writeRef(addr Slot, field Reg, value Slot) {
	switch p := addr.X.(type) {
	case projectedPointer:
		f.writeRef(p.cell(), field, value)
	case *struct{}:
		*p = struct{}{}
	case *any:
		*p = value.X
	case *float64:
		*p = value.Float()
	case *int:
		*p = value.I
	case *string:
		*p = value.Text()
	case *byte:
		*p = byte(value.I)
	case *bool:
		*p = value.Bool()
	case *float32:
		*p = float32(value.Float())
	case *complex64:
		*p = complex64(value.Complex())
	case *complex128:
		*p = value.Complex()
	case *int8:
		*p = int8(value.I)
	case *int16:
		*p = int16(value.I)
	case *int32:
		*p = int32(value.I)
	case *int64:
		*p = int64(value.I)
	case *uint:
		*p = uint(value.I)
	case *uint16:
		*p = uint16(value.I)
	case *uint32:
		*p = uint32(value.I)
	case *uint64:
		*p = uint64(value.I)
	case *uintptr:
		*p = uintptr(value.I)
	default:
		storage.Store(f.location(addr, field), value)
	}
}

// GlobalAddr returns a live native pointer to a script scalar or primitive
// slice. Enable ExposeMethods and serialize all access with the instance.
// Named types use the same underlying representations as Value.Int etc.
func (i *Instance) GlobalAddr(name string) (any, bool) {
	if i == nil || i.program == nil || i.program.code.Symbols == nil {
		return nil, false
	}
	g, ok := i.program.lookupGlobal(name)
	if !ok {
		return nil, false
	}
	p := &i.globals[g.Index]
	addr := g.Kind.globalAddress(p)
	if addr == nil {
		return nil, false
	}
	// Passing this pointer back to the same instance must recover &Global.
	// Keep the script address stable even in map keys created during init.
	if g.Kind.IsScalar() {
		if i.addresses == nil {
			i.addresses = map[any]*Slot{}
		}
		i.addresses[addr] = p
	}
	return addr, true
}

// Integer slots have a stable inline address. Other globals share the
// typed cell created on first exposure, including through a callback.
func (k Kind) globalAddress(p *Slot) any {
	if k.IsScalar() {
		return scalarAddress(p, k)
	}
	if !k.IndirectGlobal() {
		return nil
	}
	if c, ok := p.X.(sharedCell); ok {
		return c.nativePtr()
	}
	return shareCell(p, sliceCells[k]())
}

// IndirectGlobal reports whether address exposure requires a storage view.
func (k Kind) IndirectGlobal() bool {
	if k.IsSlice() {
		return k.Sequence().Elem.IsScalar()
	}
	return k.IsScalar() && k != Integer
}

// Sharing storage with Go must not change a script pointer already used
// as a map key. storage.Addressable would change its identity on exposure.
type sharedCell interface {
	storage.Cell
	nativePtr() any
}

func shareCell(p *Slot, v sharedCell) any {
	v.StoreSlot(*p)
	*p = storage.View(v)
	return v.nativePtr()
}

type integerCell[T integral] struct{ value T }

func (s *integerCell[T]) LoadSlot() Slot   { return vm.Integer(int(s.value)) }
func (s *integerCell[T]) StoreSlot(v Slot) { s.value = T(v.I) }
func (s *integerCell[T]) nativePtr() any   { return &s.value }

type boolCell bool

func (s *boolCell) LoadSlot() Slot   { return vm.Boolean(bool(*s)) }
func (s *boolCell) StoreSlot(v Slot) { *s = boolCell(v.Bool()) }
func (s *boolCell) nativePtr() any   { return (*bool)(s) }

type stringCell string

func (s *stringCell) LoadSlot() Slot   { return vm.Str(string(*s)) }
func (s *stringCell) StoreSlot(v Slot) { *s = stringCell(v.Text()) }
func (s *stringCell) nativePtr() any   { return (*string)(s) }

type floatCell float64

func (s *floatCell) LoadSlot() Slot   { return vm.Number(float64(*s)) }
func (s *floatCell) StoreSlot(v Slot) { *s = floatCell(v.Float()) }
func (s *floatCell) nativePtr() any   { return (*float64)(s) }

type float32Cell float32

func (s *float32Cell) LoadSlot() Slot   { return vm.Number(float64(*s)) }
func (s *float32Cell) StoreSlot(v Slot) { *s = float32Cell(v.Float()) }
func (s *float32Cell) nativePtr() any   { return (*float32)(s) }

type complexCell[T complex64 | complex128] struct{ value T }

func (s *complexCell[T]) LoadSlot() Slot   { return vm.Complex(complex128(s.value)) }
func (s *complexCell[T]) StoreSlot(v Slot) { s.value = T(v.Complex()) }
func (s *complexCell[T]) nativePtr() any   { return &s.value }

type sliceCell[T Scalar] []T

func (s *sliceCell[T]) LoadSlot() Slot   { return Slot{X: []T(*s)} }
func (s *sliceCell[T]) StoreSlot(v Slot) { *s = sliceOf[T](v.X) }
func (s *sliceCell[T]) nativePtr() any   { return (*[]T)(s) }

type cellPointer[T any] interface {
	*T
	sharedCell
}

func newShared[T any, P cellPointer[T]]() sharedCell { return P(new(T)) }

// Reuse a single native representation across class fields, callbacks and globals.
var scalarCells = [...]func() sharedCell{
	Boolean:        newShared[boolCell],
	Text:           newShared[stringCell],
	Floating:       newShared[floatCell],
	RuneKind:       newShared[integerCell[int32]],
	ByteKind:       newShared[integerCell[byte]],
	Int8Kind:       newShared[integerCell[int8]],
	Int16Kind:      newShared[integerCell[int16]],
	Int64Kind:      newShared[integerCell[int64]],
	UintKind:       newShared[integerCell[uint]],
	Uint16Kind:     newShared[integerCell[uint16]],
	Uint32Kind:     newShared[integerCell[uint32]],
	Uint64Kind:     newShared[integerCell[uint64]],
	UintptrKind:    newShared[integerCell[uintptr]],
	Float32Kind:    newShared[float32Cell],
	Complex64Kind:  newShared[complexCell[complex64]],
	Complex128Kind: newShared[complexCell[complex128]],
}

// Keep the slice factories out of players that do not use GlobalAddr.
var sliceCells = [...]func() sharedCell{
	Integers:        newShared[sliceCell[int]],
	boolSlice:       newShared[sliceCell[bool]],
	stringSlice:     newShared[sliceCell[string]],
	floats:          newShared[sliceCell[float64]],
	RuneSlice:       newShared[sliceCell[int32]],
	ByteSlice:       newShared[sliceCell[byte]],
	int8Slice:       newShared[sliceCell[int8]],
	int16Slice:      newShared[sliceCell[int16]],
	int64Slice:      newShared[sliceCell[int64]],
	uintSlice:       newShared[sliceCell[uint]],
	Uint16Slice:     newShared[sliceCell[uint16]],
	uint32Slice:     newShared[sliceCell[uint32]],
	uint64Slice:     newShared[sliceCell[uint64]],
	uintptrSlice:    newShared[sliceCell[uintptr]],
	float32Slice:    newShared[sliceCell[float32]],
	complex64Slice:  newShared[sliceCell[complex64]],
	complex128Slice: newShared[sliceCell[complex128]],
}
