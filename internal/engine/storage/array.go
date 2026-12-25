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
	return cloneArray(src, src.Len())
}

func cloneArray(src reflect.Value, n int) Slot {
	dst := reflect.MakeSlice(src.Type(), n, n)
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

func OwnedBytes(v any) ([]byte, bool) {
	a, _ := v.(OwnedArray)
	data, ok := a.data.([]byte)
	return data, ok
}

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

// A value conversion copies precisely n elements, including a non-nil
// empty array. Pointer conversions keep the original backing allocation.
func ConvertArray(elem reflect.Type, dst, src uint16, n int, ptr bool) func([]Slot) {
	zero := reflect.Zero(reflect.SliceOf(elem))
	return func(r []Slot) {
		a := reflect.ValueOf(r[src].X)
		if !a.IsValid() || a.Type() != zero.Type() {
			a = zero
		}
		checkArrayLength(a.Len(), n)
		if !ptr {
			r[dst] = cloneArray(a, n)
		} else if a.IsNil() {
			r[dst] = Slot{}
		} else {
			r[dst] = Slot{X: NewView(array{a.Slice3(0, n, n).Interface()})}
		}
	}
}

func checkArrayLength(length, n int) {
	if length < n {
		panic(BoundsError(fmt.Sprintf("cannot convert slice with length %d to array or pointer to array with length %d", length, n)))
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
	return func(r []Slot) {
		a, _ := r[src].X.([]Slot)
		checkArrayLength(len(a), n)
		if !ptr {
			r[dst] = Slot{X: Snapshot(a[:n])}
		} else if a == nil {
			r[dst] = Slot{}
		} else {
			r[dst] = Slot{X: NewView(Records(a[:n:n]))}
		}
	}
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
