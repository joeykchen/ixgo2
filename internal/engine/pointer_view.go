package engine

import "github.com/joeykchen/ixgo2/internal/engine/storage"

// The VM keeps the original cell and an index, never a numeric address.
// Match the layout used by go/types to fold unsafe.Sizeof constants.
type ArraySpan struct{ Element, Length, Width int }

type addressOp uint8

const (
	EraseAddress addressOp = iota + 1
	ProjectAddress
	OffsetAddress
	AddressToken
	UnwrapAddress
	WrapAddress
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

func validArrayWidth(width int) bool {
	switch width {
	case 0, 1, 2, 4, 8, 16:
		return true
	}
	return false
}

func arrayOffsetStep(offset, width int) (int, bool) {
	if width == 0 || offset%width != 0 {
		return 0, false
	}
	return offset / width, true
}

func (s *ArraySpan) valid() bool {
	// A zero span enforces array ownership without projecting elements.
	if s == nil || *s == (ArraySpan{}) {
		return true
	}
	if s.Element <= 0 || s.Length < 0 || s.Length >= int(arrayBase) {
		return false
	}
	return validArrayWidth(s.Width)
}

func validPointerRegisters(n int, dst, src, extra Reg) bool {
	return validRegisterSet(n, dst, src, extra)
}

func (c *AddressPlan) valid(n int) bool {
	if !validPointerRegisters(n, c.Dst, c.Src, c.Offset) {
		return false
	}
	if c.Op == OffsetAddress {
		return c.Array == nil && c.Element == 0
	}
	if c.Subtract || c.Wide || c.Offset != 0 {
		return false
	}
	if c.Op == AddressToken || c.Op == UnwrapAddress || c.Op == WrapAddress {
		return c.Array == nil && c.Element == 0
	}
	return c.Element > 0 && (c.Op == EraseAddress && c.Array.valid() || c.Op == ProjectAddress && c.Array == nil)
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
	case AddressToken:
		return func(r []Slot) { r[c.Dst] = Slot{I: int(addressToken(r[c.Src]))} }
	case UnwrapAddress:
		return func(r []Slot) {
			p := r[c.Src]
			if !nilAddress(p) {
				p = fieldAddress(p, 0)
			}
			r[c.Dst] = p
		}
	case WrapAddress:
		return func(r []Slot) { r[c.Dst] = wrapAddress(r[c.Src]) }
	case OffsetAddress:
		return func(r []Slot) { r[c.Dst] = shiftAddress(r[c.Src], r[c.Offset].I, c.Subtract, c.Wide) }
	}
	panic("invalid address operation")
}

// An outer record is a view of its only field. Keep the inner address
// comparable, and recover a real parent when reversing a conversion.
type recordWrapper fieldOwner

func parentAddress(owner any) Slot {
	if f, ok := owner.(fieldOwner); ok {
		return Slot{X: f.root, I: f.offset}
	}
	return Slot{X: owner}
}

func wrapAddress(p Slot) Slot {
	if nilAddress(p) {
		return p
	}
	if p.I == 1 {
		parent := parentAddress(p.X)
		if len(resolvePointer(nil, parent.X, parent.I).X.(Fields)) == 1 {
			return parent
		}
	}
	return Slot{X: recordWrapper{p.X, p.I}}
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
		case *Slot, *heapObject:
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
	if nilAddress(p) {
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

func (a *opaqueAddress) location() Slot {
	if a.array == nil || a.array.Length == 0 {
		return a.source
	}
	return projectedPointer{a}.cell()
}

func (p projectedPointer) backing() any {
	return resolvePointer(nil, p.source.X, p.source.I).X
}

func (p projectedPointer) cell() Slot {
	return Slot{X: p.backing().(storage.ElementOwner).At(p.index)}
}

// Resolve an element only when a host adapter needs its native pointer.
// Empty projections have an identity but no addressable element.
func elementPointer(x any) any {
	if p, ok := x.(projectedPointer); ok && p.array.Length != 0 {
		return p.cell().X
	}
	return x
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
	step, ok := arrayOffsetStep(n, span.Width)
	if !ok {
		panic("invalid unsafe.Pointer offset")
	}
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
		a = x.backing().(storage.ArrayView).Elements().([]T)[x.index:]
	case *Slot, *heapObject:
		if v, ok := resolvePointer(nil, x, 0).X.(*storage.Scalar[T]); ok && p.I == 0 {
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
	if !validPointerRegisters(n, c.Dst, c.Src, c.Arg) {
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
