package engine

import (
	"fmt"
	"runtime"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
)

// An array kind occupies the same two 16-bit operands as all other
// immediate kinds. A byte identifies the element and 24 bits hold length.
const (
	arrayShift      = 24
	arrayBase  Kind = 1 << arrayShift
)

// Array lengths share the slice allocation bounds, capped at the
// 24-bit length carried by the instruction. Never truncate an operand.
func ArrayLimit(isByte bool) int64 {
	return int64(min(SliceLimit(isByte), int(arrayBase)-1))
}

func ArrayOf(elem Kind, length int64) Kind { return elem<<arrayShift | Kind(length) }

func (k Kind) IsArray() bool { return k >= arrayBase }

func (k Kind) ArrayLen() int { return int(k & (arrayBase - 1)) }

func (k Kind) ArrayElem() Kind { return k >> arrayShift }

func (k Kind) SlotArray() bool {
	return k.RecordArray() || k.ArrayElem() == PointerKind || k.ArrayElem() == ReferenceKind
}

func (k Kind) ScriptArray() bool {
	return k.SlotArray() || k.ArrayElem() == Callable || k.ArrayElem().IsInterface()
}

// Select the backing slice and its typed operations once during lowering.
type arrayOps struct {
	Slice  Kind
	zero   func(int) any
	borrow func(*Slot) any
	*storage.ArrayLayout
	addCleanup func(any, cleanupTicket) runtime.Cleanup
	equal      func(any, any) bool
}

func arrayOf[T comparable]() *arrayOps {
	layout := storage.ArrayOf[T]()
	return &arrayOps{
		zero:        func(n int) any { return make([]T, n) },
		borrow:      layout.Borrow,
		ArrayLayout: layout,
		addCleanup: func(data any, ticket cleanupTicket) runtime.Cleanup {
			return runtime.AddCleanup(&data.([]T)[0], postCleanup, ticket)
		},
		equal: func(x, y any) bool { return slices.Equal(x.([]T), y.([]T)) },
	}
}

var arrayTypes [ArrayKind + 1]*arrayOps

// A backing slice and a weak pointer to one of its elements use the same
// layout. Script records, references and nested arrays all carry []Slot.
func storedArray(x any) *arrayOps {
	switch x.(type) {
	case []int, *int:
		return arrayTypes[Integer]
	case []byte, *byte:
		return arrayTypes[ByteKind]
	case []float64, *float64:
		return arrayTypes[Floating]
	case []string, *string:
		return arrayTypes[Text]
	case []bool, *bool:
		return arrayTypes[Boolean]
	case []int32, *int32:
		return arrayTypes[RuneKind]
	case []Slot, *Slot:
		return arrayTypes[Structure]
	case []any, *any:
		return arrayTypes[AnyKind]
	case []int8, *int8:
		return arrayTypes[Int8Kind]
	case []int16, *int16:
		return arrayTypes[Int16Kind]
	case []int64, *int64:
		return arrayTypes[Int64Kind]
	case []uint, *uint:
		return arrayTypes[UintKind]
	case []uint16, *uint16:
		return arrayTypes[Uint16Kind]
	case []uint32, *uint32:
		return arrayTypes[Uint32Kind]
	case []uint64, *uint64:
		return arrayTypes[Uint64Kind]
	case []uintptr, *uintptr:
		return arrayTypes[UintptrKind]
	case []float32, *float32:
		return arrayTypes[Float32Kind]
	case []complex64, *complex64:
		return arrayTypes[Complex64Kind]
	case []complex128, *complex128:
		return arrayTypes[Complex128Kind]
	case []struct{}, *struct{}:
		return arrayTypes[EmptyRecord]
	}
	return nil
}

func (k Kind) ArrayOps() *arrayOps {
	if int(k) >= len(arrayTypes) {
		return nil
	}
	return arrayTypes[k]
}

func (k Kind) ArraySlice() Kind { return arrayTypes[k.ArrayElem()].Slice }

func (k Kind) zeroArray() any { return arrayTypes[k.ArrayElem()].zero(k.ArrayLen()) }

func equalArrays(x, y any) bool { return storedArray(x).equal(x, y) }

// An array pointer can carry its entire field path, unlike a native
// slice into the backing storage. Dropping the pointer releases the owner.
func arrayReference(addr Slot, p *Slot) Slot {
	if p == nil {
		return Slot{}
	}
	arrayElements(p, OpArrayAddr)
	if heapRoot(addr.X) != nil {
		return addr
	}
	return Slot{X: p}
}

// Borrowing elements for an index never copies the whole array. An indexed
// write to immutable storage detaches once, and an exposed view stays live.
func arrayElements(dst *Slot, op Opcode) any {
	if dst.Kind() == storage.ViewKind {
		return dst.X.(storage.ArrayView).Elements()
	}
	if op == OpArrayRead {
		return dst.X
	}
	return storedArray(dst.X).borrow(dst)
}

// Repeated conversions of the same slice allocate different VM cells.
// Their addresses compare by the actual Go backing array, even for n == 0.
func pointerKey(v Slot) fieldOwner {
	switch ref := v.X.(type) {
	case *nativeRecord:
		return fieldOwner{root: ref.ptr.Interface()}
	case *opaqueAddress:
		v = ref.location()
	case projectedPointer:
		v = ref.location()
	}
	if heapRoot(v.X) != nil {
		v.X = resolvePointer(nil, v.X, v.I)
		v.I = 0
	}
	if p, ok := v.X.(*Slot); ok && v.I == 0 {
		if a, ok := p.X.(storage.Addressable); ok {
			return fieldOwner{root: a.Address()}
		}
	}
	return fieldOwner{v.X, v.I}
}

// One cast plan covers an array snapshot and a pointer into the slice.
type ArrayCast struct {
	Kind     Kind
	Dst, Src Reg
	Pointer  bool
}

func (c *ArrayCast) valid(n int) bool {
	return validRegisterSet(n, c.Dst, c.Src) && c.Kind.validArray()
}

func (c *ArrayCast) bind() func([]Slot) {
	a := c.Kind.ArrayElem().ArrayOps()
	if c.Kind.RecordArray() {
		return a.ConvertRecords(c.Dst, c.Src, c.Kind.ArrayLen(), c.Pointer)
	}
	return a.Convert(c.Dst, c.Src, c.Kind.ArrayLen(), c.Pointer)
}

type boundsOp uint8

const (
	CheckIndex boundsOp = iota + 1
	CheckSlice
	CheckLocalArray
	CheckPrefix
)

// Store operand indexes and static widths. Bind the check once for both
// freshly compiled instructions and loaded programs.
type BoundsCheck struct {
	Op                                 boundsOp
	Kind                               Kind
	Lo, Hi, Limit, Size                Reg
	Full, LowWide, HighWide, LimitWide bool
}

func (c *BoundsCheck) valid(n int) bool {
	if !validRegisterSet(n, c.Lo, c.Hi, c.Limit, c.Size) {
		return false
	}
	array := c.Kind.IsArray() && c.Kind.ArrayElem().ArrayOps() != nil
	switch c.Op {
	case CheckIndex:
		return c.Kind == Void
	case CheckLocalArray, CheckPrefix:
		return array
	case CheckSlice:
		return (array || c.Kind.IsSlice() || c.Kind == Text && !c.Full) && (c.Full || !c.LimitWide)
	}
	return false
}

const localBoundsError = "reflect.Value.Slice3: slice index out of bounds"

func (c *BoundsCheck) bind() func([]Slot) {
	size := c.Kind.ArrayLen()
	switch c.Op {
	case CheckIndex:
		return func(r []Slot) {
			if i := r[c.Lo].I; i < 0 {
				panic(storage.BoundsError(fmt.Sprintf("index out of range [%d] with length %d", uint(i), r[c.Size].I)))
			}
		}
	case CheckPrefix:
		return func(r []Slot) {
			if r[c.Limit].I > size {
				panic(localBoundsError)
			}
		}
	case CheckLocalArray:
		return func(r []Slot) {
			h, m := r[c.Hi].I, r[c.Limit].I
			if h < 0 {
				panic(storage.BoundsError("makeslice: len out of range"))
			}
			if m < h {
				panic(storage.BoundsError("makeslice: cap out of range"))
			}
			if r[c.Lo].I < 0 || r[c.Lo].I > h || m > size {
				panic(localBoundsError)
			}
		}
	case CheckSlice:
		return c.bindSlice()
	}
	panic("invalid bounds operation")
}

func (c *BoundsCheck) bindSlice() func([]Slot) {
	end, wide, prefix, suffix := c.Hi, c.HighWide, ":", ""
	if c.Full {
		end, wide, prefix, suffix = c.Limit, c.LimitWide, "::", ":"
	}
	array, label := c.Kind.IsArray(), "capacity"
	if array || c.Kind == Text {
		label = "length"
	}
	return func(r []Slot) {
		size, bound := r[c.Size].I, r[end].I
		if bound > size || bound < 0 {
			if array && bound > size || wide && bound < 0 {
				panic(storage.BoundsError(fmt.Sprintf("slice bounds out of range [%s%d] with %s %d", prefix, uint(bound), label, size)))
			}
			return
		}
		upper := r[c.Hi].I
		if upper < 0 || upper > bound {
			if c.HighWide && upper < 0 {
				panic(storage.BoundsError(fmt.Sprintf("slice bounds out of range [:%d:%d]", uint(upper), bound)))
			}
			return
		}
		if i := r[c.Lo].I; c.LowWide && i < 0 {
			panic(storage.BoundsError(fmt.Sprintf("slice bounds out of range [%d:%d%s]", uint(i), upper, suffix)))
		}
	}
}

type Fields = storage.Fields

type RecordShape struct {
	Zero  Fields
	Slots int
}

func (s *RecordShape) MaxElements() int { return storage.RecordLimit(s.Slots) }

// ArraySlots counts the backing array and all embedded values. Scalar
// elements have no shape and need only the array slot itself.
func (s *RecordShape) ArraySlots(n int) int {
	if s == nil {
		return n
	}
	return n * (1 + s.Slots)
}

func (s *RecordShape) layout(elem Kind) storage.Layout {
	zero := Slot{X: s.Zero}
	if elem == ArrayKind {
		zero = s.Zero[0]
	}
	return storage.NewLayout(zero, s.Slots)
}

// A global keeps its declared storage class even if it has no exported name.
// Records are cloned for each instance. Arrays share immutable templates
// until an indexed write or a live view requires private storage.
type globalTemplate struct {
	Kind  Kind
	shape *RecordShape
	zero  Slot
}

func (c *Code) AddAggregate(index Reg, k Kind, shape *RecordShape) {
	if c.Aggregates == nil {
		c.Aggregates = make(map[Reg]globalTemplate)
	}
	c.Aggregates[index] = globalTemplate{k, shape, k.templateSlot(shape)}
}

// The template is always immutable, including nested records inside arrays.
func (k Kind) templateSlot(shape *RecordShape) Slot {
	if k == Structure {
		return Slot{X: shape.Zero}
	}
	if k.RecordArray() {
		return Slot{X: shape.Template(k)}
	}
	return Slot{X: k.zeroArray()}
}

// A failed assertion, reflect.New and a missing collection entry must all
// produce the same zero value without exposing a shared mutable record.
func (k Kind) ZeroSlot(shape *RecordShape) Slot {
	switch {
	case k == Structure:
		return Slot{X: shape.Zero.Clone()}
	case k.IsArray():
		return k.templateSlot(shape)
	}
	return Slot{}
}

func (k Kind) validArray() bool {
	elem := k.ArrayElem()
	return elem.ArrayOps() != nil && k.ArrayLen() <= SliceLimit(elem == ByteKind)
}

func (s *RecordShape) validArray(k Kind) bool {
	return k.ArrayLen() <= s.MaxElements() && (k.ArrayElem() != ArrayKind || k.ArrayLen() == 0 || s.Zero.HoldsArray())
}

type RecordZero struct {
	Dst     Reg
	Kind    Kind
	Shape   *RecordShape `ixb:"-"`
	Missing bool
}

func (c *RecordZero) valid(n int) bool {
	if !validRegisterSet(n, c.Dst) {
		return false
	}
	if c.Kind == Structure {
		return c.Shape != nil && !c.Missing
	}
	if !c.Kind.validArray() {
		return false
	}
	if !c.Kind.RecordArray() {
		return c.Missing && c.Shape == nil
	}
	return c.Shape != nil && c.Shape.validArray(c.Kind)
}

func (c *RecordZero) bind() func([]Slot) {
	dst := c.Dst
	zero := c.Kind.templateSlot(c.Shape)
	if c.Kind == Structure || c.Missing {
		return func(r []Slot) {
			if r[dst].X == nil {
				r[dst] = storage.Copy(zero)
			}
		}
	}
	return func(r []Slot) { r[dst] = zero }
}

// Array operands only carry the storage class of an element. Nested values
// retain their zero layout separately, just as records do.
func (k Kind) ShapedElement() bool { return k == Structure || k == ArrayKind }

func (k Kind) RecordArray() bool { return k.ArrayElem().ShapedElement() }

// Ordinary arrays are immutable until an address or a write exposes their
// elements. A single immutable zero record can fill the whole template.
func (s *RecordShape) Template(k Kind) []Slot {
	a := make([]Slot, k.ArrayLen())
	if len(a) == 0 {
		return a
	}
	zero := s.layout(k.ArrayElem()).Zero
	for i := range a {
		a[i] = zero
	}
	return a
}
