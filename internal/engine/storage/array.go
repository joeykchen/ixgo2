package storage

import (
	"fmt"
	"slices"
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

// A slice converted to *[N]T may belong to the host. Only direct VM array
// storage may additionally expose element references to virtual addresses.
type OwnedArray[T any] struct {
	Array[T]
	data any // boxed once, since the backing slice and length never change
}

func OwnArray[T any](a []T) OwnedArray[T] { return OwnedArray[T]{a, a} }

func (a OwnedArray[T]) Elements() any { return a.data }

type ElementOwner interface {
	ArrayView
	At(int) any
}

type Array[T any] []T

func (a OwnedArray[T]) At(i int) any { return &a.Array[i] }

func (a Array[T]) Elements() any { return []T(a) }

func (a Array[T]) LoadSlot() Slot { return Slot{X: slices.Clone([]T(a))} }

func (a Array[T]) StoreSlot(x Slot) { copy(a, x.X.([]T)) }

func (a Array[T]) Address() any { return (*[0]T)(a) }

// A first mutation takes ownership just like a slice view. Later writes
// reuse the cell, while loads of the array value still take a snapshot.
func BorrowArray[T any](dst *Slot) any {
	a := slices.Clip(slices.Clone(dst.X.([]T)))
	*dst = View(OwnArray(a))
	return a
}

type BoundsError string

func (e BoundsError) Error() string { return "runtime error: " + string(e) }

func (BoundsError) RuntimeError() {}

func ConvertArray[T any](dst, src uint16, n int, ptr bool) func([]Slot) {
	return arrayConversion[Array[T]](dst, src, n, ptr, func(src []T) []T {
		// A zero-length array still has non-nil storage when sliced.
		return append(make([]T, 0, len(src)), src...)
	})
}

// Converting to [N]T owns a snapshot. Converting to *[N]T instead keeps
// the original backing storage, including nil for a nil slice and N == 0.
func arrayConversion[A interface {
	~[]T
	ArrayView
}, T any](dst, src uint16, n int, ptr bool, snapshot func([]T) []T) func([]Slot) {
	return func(r []Slot) {
		a, _ := r[src].X.([]T)
		if len(a) < n {
			panic(BoundsError(fmt.Sprintf("cannot convert slice with length %d to array or pointer to array with length %d", len(a), n)))
		}
		if !ptr {
			r[dst] = Slot{X: snapshot(a[:n])}
		} else if a == nil {
			r[dst] = Slot{}
		} else {
			r[dst] = Slot{X: NewView(A(a[:n:n]))}
		}
	}
}

type Records []Slot

func (a Records) Elements() any { return []Slot(a) }

func (a Records) Address() any { return (*[0]Slot)(a) }

func (a Records) LoadSlot() Slot { return Slot{X: Snapshot(a)} }

func (a Records) StoreSlot(x Slot) { Assign(a, x.X.([]Slot)) }

func BorrowRecords(dst *Slot) any {
	a := Snapshot(dst.X.([]Slot))
	*dst = View(Records(a))
	return a
}

func ConvertRecords(dst, src uint16, n int, ptr bool) func([]Slot) {
	return arrayConversion[Records](dst, src, n, ptr, Snapshot)
}

// FastElements exposes an existing backing slice when no detachment is needed.
func FastElements(dst *Slot, p *Slot, edit bool) bool {
	if p == nil {
		return false
	}
	if !edit && p.Kind != ViewKind {
		dst.X = p.X
		return true
	}
	if p.Kind == ViewKind {
		switch av := p.X.(type) {
		case OwnedArray[int]:
			dst.X = av.data
			return true
		case OwnedArray[float64]:
			dst.X = av.data
			return true
		case OwnedArray[bool]:
			dst.X = av.data
			return true
		case OwnedArray[byte]:
			dst.X = av.data
			return true
		case OwnedArray[any]:
			dst.X = av.data
			return true
		case ArrayView:
			dst.X = av.Elements()
			return true
		}
	}
	return false
}
