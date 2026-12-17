package engine

import (
	"fmt"
	"reflect"
	"slices"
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
	Slice   Kind
	elem    reflect.Type
	zero    func(int) any
	convert func(Reg, Reg, int, bool) func([]Slot)
	borrow  func(*Slot) any
	weaken  func(any) weakTarget
	equal   func(any, any) bool
}

func arrayOf[T comparable]() *arrayOps {
	return &arrayOps{
		elem:    reflect.TypeFor[T](),
		zero:    func(n int) any { return make([]T, n) },
		convert: convertSliceArray[T],
		borrow:  borrowArray[T],
		weaken:  weakenCell[T],
		equal:   func(x, y any) bool { return slices.Equal(x.([]T), y.([]T)) },
	}
}

var arrayTypes [ArrayKind + 1]*arrayOps

var storedArrays [reflect.Struct + 1]*arrayOps

func storedArray(x any) *arrayOps {
	// Private slot arrays and native []struct{} both have struct elements.
	if _, ok := x.([]Slot); ok {
		return arrayTypes[Structure]
	}
	return storedArrays[reflect.TypeOf(x).Elem().Kind()]
}

func (k Kind) ArrayOps() *arrayOps {
	if int(k) >= len(arrayTypes) {
		return nil
	}
	return arrayTypes[k]
}

func (k Kind) ArraySlice() Kind { return arrayTypes[k.ArrayElem()].Slice }

func (k Kind) zeroArray() any { return arrayTypes[k.ArrayElem()].zero(k.ArrayLen()) }

func (k Kind) arrayType() reflect.Type {
	return reflect.ArrayOf(k.ArrayLen(), arrayTypes[k.ArrayElem()].elem)
}

func (v Value) arraySnapshot() any {
	return reflect.ValueOf(readStorage(v.slot).X).Convert(v.k.arrayType()).Interface()
}

func equalArrays(x, y any) bool { return storedArray(x).equal(x, y) }

// Ordinary arrays share immutable storage until a write. Once a slice
// exposes an array, subsequent writes to its variable must keep those elements
// in place. Only addressable locations can contain a sharedArray.
type arrayView interface {
	storageCell
	elements() any
	address() any
}

// A slice converted to *[N]T may belong to the host. Only direct VM array
// storage may additionally expose element references to virtual addresses.
type ownedArray[T any] struct {
	sharedArray[T]
	data any // boxed once, since the backing slice and length never change
}

func ownArray[T any](a []T) ownedArray[T] { return ownedArray[T]{a, a} }

func (a ownedArray[T]) elements() any { return a.data }

type elementOwner interface{ at(int) any }

type sharedArray[T any] []T

func (a ownedArray[T]) at(i int) any { return &a.sharedArray[i] }

func (a sharedArray[T]) elements() any { return []T(a) }

func (a sharedArray[T]) load() Slot { return Slot{X: slices.Clone([]T(a))} }

func (a sharedArray[T]) store(x Slot) { copy(a, x.X.([]T)) }

func (a sharedArray[T]) address() any { return (*[0]T)(a) }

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
	if dst.Kind == viewKind {
		return dst.X.(arrayView).elements()
	}
	if op == OpArrayRead {
		return dst.X
	}
	return storedArray(dst.X).borrow(dst)
}

// A first mutation takes ownership just like a slice view. Later writes
// reuse the cell, while loads of the array value still take a snapshot.
func borrowArray[T any](dst *Slot) any {
	a := slices.Clip(slices.Clone(dst.X.([]T)))
	*dst = viewSlot(ownArray(a))
	return a
}

// Repeated conversions of the same slice allocate different VM cells.
// Their addresses compare by the actual Go backing array, even for n == 0.
func pointerKey(v Slot) fieldOwner {
	switch ref := v.X.(type) {
	case *opaqueAddress:
		if ref.index != 0 {
			return fieldOwner{pointerKey(ref.source), ref.index}
		}
		v = ref.source
	case projectedPointer:
		if ref.array.Length == 0 {
			return pointerKey(ref.source)
		}
		v = ref.cell()
	}
	if heapRoot(v.X) != nil {
		v.X = resolvePointer(nil, v.X, v.I)
		v.I = 0
	}
	if p, ok := v.X.(*Slot); ok && v.I == 0 {
		if a, ok := p.X.(interface{ address() any }); ok {
			return fieldOwner{root: a.address()}
		}
	}
	return fieldOwner{v.X, v.I}
}

type arrayError string

func (e arrayError) Error() string { return "runtime error: " + string(e) }

func (arrayError) RuntimeError() {}

// One cast plan covers an array snapshot and a pointer into the slice.
type ArrayCast struct {
	Kind     Kind
	Dst, Src Reg
	Pointer  bool
}

func (c *ArrayCast) valid(n int) bool {
	return int(max(c.Dst, c.Src)) < n && c.Kind.validArray() && c.Kind.ArrayElem().ArrayOps().convert != nil
}

func (c *ArrayCast) bind() func([]Slot) {
	return c.Kind.ArrayElem().ArrayOps().convert(c.Dst, c.Src, c.Kind.ArrayLen(), c.Pointer)
}

func convertSliceArray[T any](dst, src Reg, n int, ptr bool) func([]Slot) {
	return arrayConversion[sharedArray[T]](dst, src, n, ptr, func(src []T) []T {
		// A zero-length array still has non-nil storage when sliced.
		return append(make([]T, 0, len(src)), src...)
	})
}

// Converting to [N]T owns a snapshot. Converting to *[N]T instead keeps
// the original backing storage, including nil for a nil slice and N == 0.
func arrayConversion[A interface {
	~[]T
	arrayView
}, T any](dst, src Reg, n int, ptr bool, snapshot func([]T) []T) func([]Slot) {
	return func(r []Slot) {
		a := sliceOf[T](r[src].X)
		if len(a) < n {
			panic(arrayError(fmt.Sprintf("cannot convert slice with length %d to array or pointer to array with length %d", len(a), n)))
		}
		if !ptr {
			r[dst] = Slot{X: snapshot(a[:n])}
		} else if a == nil {
			r[dst] = Slot{}
		} else {
			r[dst] = Slot{X: viewCell(A(a[:n:n]))}
		}
	}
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
	if int(max(c.Lo, c.Hi, c.Limit, c.Size)) >= n {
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
				panic(arrayError(fmt.Sprintf("index out of range [%d] with length %d", uint(i), r[c.Size].I)))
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
				panic(arrayError("makeslice: len out of range"))
			}
			if m < h {
				panic(arrayError("makeslice: cap out of range"))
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
				panic(arrayError(fmt.Sprintf("slice bounds out of range [%s%d] with %s %d", prefix, uint(bound), label, size)))
			}
			return
		}
		upper := r[c.Hi].I
		if upper < 0 || upper > bound {
			if c.HighWide && upper < 0 {
				panic(arrayError(fmt.Sprintf("slice bounds out of range [:%d:%d]", uint(upper), bound)))
			}
			return
		}
		if i := r[c.Lo].I; c.LowWide && i < 0 {
			panic(arrayError(fmt.Sprintf("slice bounds out of range [%d:%d%s]", uint(i), upper, suffix)))
		}
	}
}
