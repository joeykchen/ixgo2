package engine

import (
	"reflect"

	"github.com/goplus/ixgo2/internal/vm"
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

type nilPointerError struct{}

func (nilPointerError) Error() string {
	return "runtime error: invalid memory address or nil pointer dereference"
}

func (nilPointerError) RuntimeError() {}

// A nil pointer boxed as a native value still uses the script panic format.
// Match exact types, leaving host-defined pointers and records alone.
func nilHostPointer(v any) bool {
	switch v.(type) {
	case *bool, *string, *any,
		*int, *int8, *int16, *int32, *int64,
		*uint, *uint8, *uint16, *uint32, *uint64, *uintptr,
		*float32, *float64, *complex64, *complex128:
		return reflect.ValueOf(v).IsNil()
	}
	return false
}

// Keep nested paths comparable without tying addresses to an old backing
// record. Assigning a replacement to an ancestor preserves field identity.
type fieldOwner struct {
	root   any
	offset int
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
	case fieldOwner:
		p = resolvePointer(regs, owner.root, owner.offset)
	}
	return fieldSlot(p, offset)
}

func fieldSlot(p *Slot, field int) *Slot {
	if field == 0 {
		return p
	}
	return &p.X.(Fields)[field-1]
}

func (f *Func) location(addr Slot, field Reg) *Slot {
	return fieldSlot(resolvePointer(f.state.Regs, addr.X, addr.I), int(field))
}

// Resolve both offsets on every access. The owning record may have
// been replaced since an earlier access or suspension.
func scriptCell(addr *Slot, field Reg) *Slot {
	p, ok := addr.X.(*Slot)
	if !ok {
		return nil
	}
	if off := addr.I; off != 0 {
		if off < 0 {
			return nil
		}
		p = &p.X.(Fields)[off-1]
	}
	if field != 0 {
		p = &p.X.(Fields)[field-1]
	}
	return p
}

// Only scalar cells allow bypassing storeStorage on writes.
func plainCell(addr *Slot, field Reg) *Slot {
	p := scriptCell(addr, field)
	if p == nil || p.X != nil {
		return nil
	}
	return p
}

func (f *Func) loadRef(dst, addr *Slot, field Reg) {
	if p := scriptCell(addr, field); p != nil {
		loadStorage(dst, p)
		return
	}
	*dst = f.readRef(*addr, field)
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
		return Slot{F: *p}
	case *int:
		return Slot{I: *p}
	case *string:
		return Slot{Text: *p}
	case *byte:
		return Slot{I: int(*p)}
	case *bool:
		return Slot{B: *p}
	case *float32:
		return Slot{F: float64(*p)}
	case *complex64:
		return ComplexSlot(complex128(*p))
	case *complex128:
		return ComplexSlot(*p)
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
		return readStorage(*f.location(addr, field))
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
		*p = value.F
	case *int:
		*p = value.I
	case *string:
		*p = value.Text
	case *byte:
		*p = byte(value.I)
	case *bool:
		*p = value.B
	case *float32:
		*p = float32(value.F)
	case *complex64:
		*p = complex64(readComplex(&value))
	case *complex128:
		*p = readComplex(&value)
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
		storeStorage(f.location(addr, field), value)
	}
}

// The Go backend reserves this extension tag for live cells. The tag is
// never copied out by a load, or stored on ordinary boxed interface values.
const viewKind vm.Kind = 128

// A cell can use native storage while preserving its VM address.
type storageCell interface {
	load() Slot
	store(Slot)
}

// Mark live storage only when a cell first exposes its backing memory.
// Ordinary fields (including host values of arbitrary types) take no
// interface assertion on load or store.
func viewSlot(cell storageCell) Slot { return Slot{Kind: viewKind, X: cell} }

func viewCell(cell storageCell) *Slot { v := viewSlot(cell); return &v }

func loadStorage(dst, src *Slot) {
	if src.Kind == viewKind {
		if a, ok := src.X.(*anyField); ok {
			*dst = a.value
			return
		}
		*dst = src.X.(storageCell).load()
		return
	}
	*dst = *src
}

func readStorage(v Slot) Slot {
	loadStorage(&v, &v)
	return v
}

func storeStorage(dst *Slot, v Slot) { storeSlot(dst, &v) }

// Pass addressable results directly to avoid copying a full slot on each
// host write. Preserve live backing storage when replacing a record.
func storeSlot(dst, src *Slot) {
	if dst.Kind == viewKind {
		dst.X.(storageCell).store(*src)
	} else if x, ok := dst.X.(Fields); ok {
		assignSlots(x, src.X.(Fields))
	} else {
		*dst = *src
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
	var addr any
	switch g.Kind {
	case Integer:
		addr = &p.I
	case Floating:
		addr = &p.F
	case Boolean:
		addr = &p.B
	default:
		if !g.Kind.IndirectGlobal() {
			return nil, false
		}
		cell, ok := p.X.(*globalView)
		if !ok {
			val := reflect.ValueOf(Value{readStorage(*p), g.Kind}.underlyingValue())
			cell = &globalView{v: reflect.New(val.Type()).Elem(), k: g.Kind}
			cell.v.Set(val)
			*p = viewSlot(cell)
		}
		addr = cell.v.Addr().Interface()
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

// int, float64 and bool already have a matching field in a slot. Other
// addressable globals need a native cell only on the first host lookup.
func (k Kind) IndirectGlobal() bool {
	if k.IsSlice() {
		return k.Sequence().Elem.IsScalar()
	}
	return k.IsScalar() && k != Integer && k != Floating && k != Boolean
}

type globalView struct {
	v reflect.Value
	k Kind
}

func (c *globalView) load() Slot {
	if c.k.IsSlice() {
		return Slot{X: c.v.Interface()}
	}
	return scalarSlot(c.v)
}

func (c *globalView) store(s Slot) {
	c.v.Set(reflect.ValueOf(Value{s, c.k}.underlyingValue()))
}

type addressOp uint8

const (
	EraseAddress addressOp = iota + 1
	ProjectAddress
	OffsetAddress
)

// Only register numbers and static type information survive a round trip.
// Runtime addresses belong to the instance evaluating the instructions.
type AddressPlan struct {
	Op               addressOp
	Dst, Src, Offset Reg
	Element          int
	Array            *ArraySpan
	Subtract, Wide   bool
}

func (s *ArraySpan) valid() bool {
	// A zero span enforces array ownership without projecting elements.
	if s == nil || *s == (ArraySpan{}) {
		return true
	}
	if s.Element <= 0 || s.Length < 0 || s.Length >= int(arrayBase) {
		return false
	}
	switch s.Width {
	case 0, 1, 2, 4, 8, 16:
		return true
	}
	return false
}

func (c *AddressPlan) valid(n int) bool {
	if int(max(c.Dst, c.Src, c.Offset)) >= n {
		return false
	}
	if c.Op == OffsetAddress {
		return c.Array == nil && c.Element == 0
	}
	if c.Element <= 0 || c.Subtract || c.Wide || c.Offset != 0 {
		return false
	}
	return c.Op == EraseAddress && c.Array.valid() || c.Op == ProjectAddress && c.Array == nil
}

func (c *AddressPlan) bind() func([]Slot) {
	switch c.Op {
	case EraseAddress:
		return func(r []Slot) { r[c.Dst] = opaquePointer(r[c.Src], c.Element, c.Array) }
	case ProjectAddress:
		return func(r []Slot) {
			a, _ := r[c.Src].X.(*opaqueAddress)
			r[c.Dst] = a.pointer(c.Element)
		}
	case OffsetAddress:
		return func(r []Slot) { r[c.Dst] = shiftAddress(r[c.Src], r[c.Offset].I, c.Subtract, c.Wide) }
	}
	panic("invalid address operation")
}

// An unsafe.Pointer can only retain an existing VM location. Never derive
// a Go address from integers, or reinterpret the layout of native memory.
type opaqueAddress struct {
	source  Slot
	element int
	array   *ArraySpan
	index   int
}

func (k Kind) IsAddress() bool { return k == PointerKind || k == OpaqueKind }

func managedCell(x any, offset int) bool {
	for offset >= 0 {
		switch root := x.(type) {
		case *Slot:
			return true
		case fieldOwner:
			x, offset = root.root, root.offset
		default:
			return false
		}
	}
	return false
}

func opaquePointer(p Slot, element int, span *ArraySpan) Slot {
	if v, ok := p.X.(projectedPointer); ok {
		return Slot{X: v.opaqueAddress}
	}
	if p.X == nil && p.I == 0 {
		return Slot{}
	}
	if !managedCell(p.X, p.I) {
		panic("unsafe.Pointer requires a script location")
	}
	if span != nil {
		loc := resolvePointer(nil, p.X, p.I)
		if _, owned := loc.X.(elementOwner); !owned {
			panic("unsafe.Pointer requires a script array")
		}
	}
	return Slot{X: &opaqueAddress{source: p, element: element, array: span}}
}

func (a *opaqueAddress) pointer(element int) Slot {
	if a == nil {
		return Slot{}
	}
	if a.array != nil && a.array.Element == element && (a.array.Length > 0 || a.element == 0) {
		return Slot{X: projectedPointer{a}}
	}
	if a.index != 0 || a.element != element {
		panic("incompatible unsafe.Pointer element type")
	}
	return a.source
}
