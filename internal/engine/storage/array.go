package storage

import (
	"strconv"
	"unsafe"
)

type Addressable interface {
	Cell
	Address() any
}

// Ordinary arrays share immutable storage until a write. Once a slice
// exposes an array, subsequent assignments must update the same elements.
type ArrayView interface {
	Addressable
	Elements() any
}

// ArrayLayout binds typed slice operations once per VM sequence.
// Ordinary element types share a single view and method set.
type ArrayLayout struct {
	convert func(any, int, bool) any // n < 0 copies the whole backing slice
	store   func(any, any)
	address func(any, int) any    // index -1 returns the comparable *[0]T identity
	Length  func(any) (int, bool) // reports a non-nil backing slice of this type
	MaxLen  uint64
	restore func(any, int) any // checked first element and extent from a weak reference or finalizer
	weaken  func(*ArrayLayout, any) WeakTarget
}

// Go's gc runtime uses at most 48 heap address bits. Distinguish requests
// that cannot fit even there from otherwise valid sizes beyond the VM quota.
// MaxMakeLen is zero for elements without backing storage.
func MaxMakeLen[T any]() uint64 {
	const maxBytes = min(uint64(1)<<48, uint64(^uintptr(0)))
	var zero T
	if size := unsafe.Sizeof(zero); size != 0 {
		return maxBytes / uint64(size)
	}
	return 0
}

func ArrayOf[T any]() *ArrayLayout {
	return &ArrayLayout{
		convert: func(x any, n int, ptr bool) any {
			a, _ := x.([]T)
			if n < 0 {
				n = len(a)
			}
			checkArrayLength(len(a), n)
			if ptr {
				if a == nil {
					return nil
				}
				if n == len(a) && n == cap(a) {
					return x
				}
				return a[:n:n]
			}
			dst := make([]T, n)
			copy(dst, a)
			return dst
		},
		store: func(dst, src any) { copy(dst.([]T), src.([]T)) },
		address: func(x any, i int) any {
			a := x.([]T)
			if i == -1 {
				return (*[0]T)(a)
			}
			return &a[i]
		},
		Length: func(x any) (int, bool) {
			a, _ := x.([]T)
			return len(a), a != nil
		},
		MaxLen:  MaxMakeLen[T](),
		restore: func(x any, n int) any { return unsafe.Slice(x.(*T), n) },
		weaken:  weaken[T],
	}
}

type array struct {
	data   any
	layout *ArrayLayout
}

func (a array) Elements() any { return a.data }

func (a array) LoadSlot() Slot { return Slot{X: a.layout.convert(a.data, -1, false)} }

func (a array) StoreSlot(x Slot) { a.layout.store(a.data, x.X) }

func (a array) Address() any { return a.layout.address(a.data, -1) }

func (l *ArrayLayout) view(data any) *Slot {
	if _, ok := data.([]Slot); ok {
		return newArrayCell(recordView{data})
	}
	return newArrayCell(array{data, l})
}

// Allocate the addressable register and its immutable view together.
func newArrayCell[T any, P interface {
	*T
	ArrayView
}](view T) *Slot {
	p := &struct {
		cell Slot
		view T
	}{view: view}
	p.cell = View(P(&p.view))
	return &p.cell
}

// A slice converted to *[N]T may belong to the host. Only direct VM array
// storage may additionally expose element references to virtual addresses.
type OwnedArray struct{ array }

func (l *ArrayLayout) Own(data any) OwnedArray { return OwnedArray{array{data, l}} }

func (a OwnedArray) At(i int) any { return a.layout.address(a.data, i) }

// Retain the registered element type and extent, never the allocation.
func (a OwnedArray) FinalizerTarget() (any, func(any) OwnedArray) {
	l := a.layout
	n, _ := l.Length(a.data)
	return a.At(0), func(p any) OwnedArray { return l.Own(l.restore(p, n)) }
}

// Only fresh backing allocations can own GC callbacks. Empty and
// zero-width arrays can share an address with unrelated values.
func OwnedBacking(x any) any {
	switch a := x.(type) {
	case OwnedArray:
		if n, _ := a.layout.Length(a.data); n != 0 && a.layout.MaxLen != 0 {
			return a.data
		}
	case ownedRecords:
		if len(a.slots()) != 0 {
			return a.data
		}
	}
	return nil
}

type ElementOwner interface {
	ArrayView
	At(int) any
}

// A first mutation takes ownership just like a slice view. Later writes
// reuse the cell, while loads of the array value still take a snapshot.
func (l *ArrayLayout) Borrow(dst *Slot) any {
	data := l.convert(dst.X, -1, false)
	*dst = View(l.Own(data))
	return data
}

type BoundsError string

func (e BoundsError) Error() string { return "runtime error: " + string(e) }

func (BoundsError) RuntimeError() {}

// A value conversion copies precisely n elements, including a non-nil
// empty array. Pointer conversions keep the original backing allocation.
func (l *ArrayLayout) Convert(dst, src uint16, n int, ptr bool) func([]Slot) {
	return func(r []Slot) {
		data := l.convert(r[src].X, n, ptr)
		if ptr && data != nil {
			data = l.view(data)
		}
		r[dst] = Slot{X: data}
	}
}

func checkArrayLength(length, n int) {
	if length < n {
		panic(BoundsError("cannot convert slice with length " + strconv.Itoa(length) + " to array or pointer to array with length " + strconv.Itoa(n)))
	}
}

// Keep the boxed []Slot so indexing never boxes the slice again.
type recordView struct{ data any }

func (a recordView) slots() []Slot    { return a.data.([]Slot) }
func (a recordView) Elements() any    { return a.data }
func (a recordView) Address() any     { return (*[0]Slot)(a.slots()) }
func (a recordView) LoadSlot() Slot   { return Slot{X: Snapshot(a.slots())} }
func (a recordView) StoreSlot(x Slot) { Assign(a.slots(), x.X.([]Slot)) }

// Only a detached snapshot owns its backing storage.
type ownedRecords struct{ recordView }

func BorrowRecords(dst *Slot) any {
	v := recordView{Snapshot(dst.X.([]Slot))}
	*dst = View(ownedRecords{v})
	return v.data
}

func (l *ArrayLayout) ConvertRecords(dst, src uint16, n int, ptr bool) func([]Slot) {
	if ptr {
		return l.Convert(dst, src, n, true)
	}
	return func(r []Slot) {
		a, _ := r[src].X.([]Slot)
		checkArrayLength(len(a), n)
		r[dst] = Slot{X: Snapshot(a[:n])}
	}
}

// FastElements exposes an existing backing slice when no detachment is needed.
func FastElements(dst *Slot, p *Slot, edit bool) bool {
	if p == nil {
		return false
	}
	if edit && p.Kind() != ViewKind {
		return false
	}
	data, ok := arrayElements(*p)
	if !ok {
		return false
	}
	*dst = Slot{X: data}
	return true
}

func arrayElements(v Slot) (any, bool) {
	if view, ok := arrayView(v); ok {
		return view.Elements(), true
	}
	if v.Kind() == ViewKind {
		return nil, false
	}
	return v.X, true
}

func arrayView(v Slot) (ArrayView, bool) {
	if v.Kind() != ViewKind {
		return nil, false
	}
	av, ok := v.X.(ArrayView)
	return av, ok
}
