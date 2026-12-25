package storage

import (
	"fmt"
	"reflect"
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

// A single view type keeps a boxed slice header for the lifetime of the
// cell. The element type is needed only for copying or taking an address.
type array struct{ data any }

func (a array) Elements() any { return a.data }

func (a array) LoadSlot() Slot {
	src := reflect.ValueOf(a.data)
	dst := reflect.MakeSlice(src.Type(), src.Len(), src.Len())
	reflect.Copy(dst, src)
	return Slot{X: dst.Interface()}
}

func (a array) StoreSlot(x Slot) { reflect.Copy(reflect.ValueOf(a.data), reflect.ValueOf(x.X)) }

func (a array) Address() any {
	v := reflect.ValueOf(a.data)
	return v.Convert(reflect.PointerTo(reflect.ArrayOf(0, v.Type().Elem()))).Interface()
}

// A slice converted to *[N]T may belong to the host. Only direct VM array
// storage may additionally expose element references to virtual addresses.
type OwnedArray struct{ array }

func OwnArray[T any](a []T) OwnedArray { return OwnedArray{array{a}} }

type ElementOwner interface {
	ArrayView
	At(int) any
}

func (a OwnedArray) At(i int) any { return reflect.ValueOf(a.data).Index(i).Addr().Interface() }

// A first mutation takes ownership just like a slice view. Later writes
// reuse the cell, while loads of the array value still take a snapshot.
func BorrowArray[T any](dst *Slot) any {
	a := slices.Clip(slices.Clone(dst.X.([]T)))
	v := OwnArray(a)
	*dst = View(v)
	return v.data
}

type BoundsError string

func (e BoundsError) Error() string { return "runtime error: " + string(e) }

func (BoundsError) RuntimeError() {}

func ConvertArray[T any](dst, src uint16, n int, ptr bool) func([]Slot) {
	return arrayConversion(dst, src, n, ptr, func(a []T) ArrayView { return array{a} }, func(src []T) []T {
		// A zero-length array still has non-nil storage when sliced.
		return append(make([]T, 0, len(src)), src...)
	})
}

// Converting to [N]T owns a snapshot. Converting to *[N]T instead keeps
// the original backing storage, including nil for a nil slice and N == 0.
func arrayConversion[T any](dst, src uint16, n int, ptr bool, view func([]T) ArrayView, snapshot func([]T) []T) func([]Slot) {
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
			r[dst] = Slot{X: NewView(view(a[:n:n]))}
		}
	}
}

type Records []Slot

func (a Records) Elements() any { return []Slot(a) }

func (a Records) Address() any { return (*[0]Slot)(a) }

func (a Records) LoadSlot() Slot { return Slot{X: Snapshot(a)} }

func (a Records) StoreSlot(x Slot) { Assign(a, x.X.([]Slot)) }

// Keep one boxed slice header for repeated accesses to owned records.
type ownedRecords struct {
	Records
	data any
}

func (a ownedRecords) Elements() any { return a.data }

func BorrowRecords(dst *Slot) any {
	a := Snapshot(dst.X.([]Slot))
	v := ownedRecords{a, a}
	*dst = View(v)
	return v.data
}

func ConvertRecords(dst, src uint16, n int, ptr bool) func([]Slot) {
	return arrayConversion(dst, src, n, ptr, func(a []Slot) ArrayView { return Records(a) }, Snapshot)
}

// FastElements exposes an existing backing slice when no detachment is needed.
func FastElements(dst *Slot, p *Slot, edit bool) bool {
	if p == nil {
		return false
	}
	if p.Kind != ViewKind {
		if edit {
			return false
		}
		dst.X = p.X
		return true
	}
	av, ok := p.X.(ArrayView)
	if !ok {
		return false
	}
	dst.X = av.Elements()
	return true
}
