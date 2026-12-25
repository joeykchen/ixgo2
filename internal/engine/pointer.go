package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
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

func (v Value) isPointer(t reflect.Type) bool {
	return v.k == HostPointer && reflect.TypeOf(v.slot.X) == t
}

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

// Nested fields keep the path from the owning cell even after assignment.
func fieldAddress(base Slot, index int) Slot {
	owner := base.X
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

func (f *Func) loadRef(dst, addr *Slot, field Reg) {
	if p := storage.ScriptCell(addr, field); p != nil {
		storage.Load(dst, p)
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
			val := reflect.ValueOf(Value{storage.Read(*p), g.Kind}.underlyingValue())
			cell = &globalView{v: reflect.New(val.Type()).Elem(), k: g.Kind}
			cell.v.Set(val)
			*p = storage.View(cell)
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

func (c *globalView) LoadSlot() Slot {
	if c.k.IsSlice() {
		return Slot{X: c.v.Interface()}
	}
	return scalarSlot(c.v)
}

func (c *globalView) StoreSlot(s Slot) {
	c.v.Set(reflect.ValueOf(Value{s, c.k}.underlyingValue()))
}

// The VM keeps the original cell and an index, never a numeric address.
// Match the layout used by go/types to fold unsafe.Sizeof constants.
type ArraySpan struct{ Element, Length, Width int }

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
		if _, owned := loc.X.(storage.ElementOwner); !owned {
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

// Keep the provenance on conversion to *T, even for the first element.
// For ordinary loads and stores reuse the existing checked slice references.
type projectedPointer struct{ *opaqueAddress }

func (p projectedPointer) cell() Slot {
	s := resolvePointer(nil, p.source.X, p.source.I)
	return Slot{X: s.X.(storage.ElementOwner).At(p.index)}
}

func shiftAddress(v Slot, n int, sub, wide bool) Slot {
	if n == 0 {
		return v
	}
	p, _ := v.X.(*opaqueAddress)
	if p == nil || p.array == nil || wide && n < 0 {
		panic("invalid unsafe.Pointer offset")
	}
	span := p.array
	if span.Width == 0 || n%span.Width != 0 {
		panic("invalid unsafe.Pointer offset")
	}
	step := n / span.Width
	if sub {
		step = -step
	}
	if step < -p.index || step >= span.Length-p.index {
		panic("unsafe.Pointer offset outside array")
	}
	next := *p
	next.index += step
	return Slot{X: &next}
}

// Choose the representation once during lowering, for both the address
// and the eventual slice. Native pointers never enter this table.
type viewOps struct {
	cell  func(int) storage.Cell
	slice func(Slot, int) Slot
}

func wordViews[T storage.Word]() viewOps {
	return viewOps{
		cell:  func(n int) storage.Cell { return &storage.Scalar[T]{T(n)} },
		slice: func(p Slot, n int) Slot { return Slot{X: viewSlice[T](p, n)} },
	}
}

var ViewTypes = map[Kind]viewOps{
	Integer: wordViews[int](), ByteKind: wordViews[byte](), Uint64Kind: wordViews[uint64](),
}

// Keep the checked source with the immutable text for StringData. The
// local-origin check also rejects strings passed back by another instance.
type stringView struct{ ptr Slot }

func viewSlice[T storage.Word](p Slot, n int) []T {
	if p.X == nil && n == 0 {
		return nil
	}
	var a []T
	switch x := p.X.(type) {
	case projectedPointer:
		s := resolvePointer(nil, x.source.X, x.source.I)
		a = s.X.(storage.ArrayView).Elements().([]T)[x.index:]
	case *Slot:
		if v, ok := x.X.(*storage.Scalar[T]); ok && p.I == 0 {
			a = v[:]
		}
	}
	if a == nil || n > len(a) {
		panic("unsafe view exceeds script storage")
	}
	return a[:n:n]
}

func sequencePointer[T storage.Word](s []T, i, elem, width int, indexed, owned bool) Slot {
	if indexed {
		_ = s[i]
	} else if s == nil {
		return Slot{}
	}
	if !owned {
		panic("unsafe.SliceData requires a script slice")
	}
	a := storage.OwnArray(s[:cap(s)])
	p := &opaqueAddress{source: Slot{X: storage.NewView(a)}, array: &ArraySpan{elem, cap(s), width}, index: i}
	return Slot{X: projectedPointer{p}}
}

// Store the compiler's provenance checks, not any instance's backing data.
type ViewPlan struct {
	Op                      string
	Dst, Src, Arg           Reg
	Kind                    Kind
	Element                 int
	Owned, Literal, Indexed bool
}

func (c *ViewPlan) valid(n int) bool {
	if int(max(c.Dst, c.Src, c.Arg)) >= n {
		return false
	}
	switch c.Op {
	case "SliceData":
		return (c.Kind == Integers || c.Kind == ByteSlice) && c.Element > 0 && !c.Literal &&
			(c.Indexed && c.Owned || !c.Indexed && c.Arg == 0)
	case "StringData":
		return c.Kind == Void && c.Element > 0 && !c.Indexed && c.Arg == 0
	}
	if c.Owned || c.Literal || c.Indexed || c.Element != 0 {
		return false
	}
	_, ok := ViewTypes[c.Kind]
	switch c.Op {
	case "cell":
		return ok && c.Src == 0 && c.Arg == 0
	case "Slice":
		return ok
	case "String":
		return c.Kind == ByteKind
	}
	return false
}

func (c *ViewPlan) bind() func([]Slot) {
	ops := ViewTypes[c.Kind]
	switch c.Op {
	case "cell":
		return func(r []Slot) {
			p := r[c.Dst]
			cell := resolvePointer(r, p.X, p.I)
			if cell.X == nil {
				*cell = storage.View(ops.cell(cell.I))
			}
		}
	case "String", "Slice":
		view := ops.slice
		if c.Op == "String" {
			view = func(p Slot, n int) Slot { return Slot{Text: string(viewSlice[byte](p, n)), X: stringView{p}} }
		}
		return func(r []Slot) {
			addr, size := r[c.Src], r[c.Arg].I
			if size < 0 || size > MaxElements {
				panic(storage.BoundsError("unsafe." + c.Op + ": len out of range"))
			}
			if addr.X == nil && size > 0 {
				panic(storage.BoundsError("unsafe." + c.Op + ": ptr is nil and len is not zero"))
			}
			r[c.Dst] = view(addr, size)
		}
	case "StringData":
		return func(r []Slot) { r[c.Dst] = c.stringData(r[c.Src]) }
	case "SliceData":
		if c.Kind == Integers {
			return bindSliceData[int](c, 8)
		}
		return bindSliceData[byte](c, 1)
	}
	panic("invalid memory view operation")
}

func (c *ViewPlan) stringData(v Slot) Slot {
	if p, ok := v.X.(stringView); ok && c.Owned {
		return p.ptr
	}
	if v.Text == "" {
		return Slot{}
	}
	if !c.Literal {
		panic("unsafe.StringData requires a script string")
	}
	return sequencePointer([]byte(v.Text), 0, c.Element, 1, false, true)
}

func bindSliceData[T storage.Word](c *ViewPlan, width int) func([]Slot) {
	return func(r []Slot) {
		at := 0
		if c.Indexed {
			at = r[c.Arg].I
		}
		r[c.Dst] = sequencePointer(sliceOf[T](r[c.Src].X), at, c.Element, width, c.Indexed, c.Owned)
	}
}
