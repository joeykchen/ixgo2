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

func newElementsView(data any) *Slot {
	if records, ok := data.([]Slot); ok {
		return NewView(Records(records))
	}
	return NewView(array{data})
}

// A single view type keeps a boxed slice header for the lifetime of the
// cell. The element type is needed only for copying or taking an address.
type array struct{ data any }

func (a array) Elements() any { return a.data }

func (a array) value() reflect.Value { return reflect.ValueOf(a.data) }

func (a array) LoadSlot() Slot {
	src := a.value()
	return cloneArray(src, src.Len())
}

func cloneArray(src reflect.Value, n int) Slot {
	dst := reflect.MakeSlice(src.Type(), n, n)
	reflect.Copy(dst, src)
	return Slot{X: dst.Interface()}
}

func (a array) StoreSlot(x Slot) {
	reflect.Copy(a.value(), reflect.ValueOf(x.X))
}

func (a array) address(n int) any {
	v := a.value()
	return v.Convert(reflect.PointerTo(reflect.ArrayOf(n, v.Type().Elem()))).Interface()
}

func (a array) Address() any { return a.address(0) }

// A slice converted to *[N]T may belong to the host. Only direct VM array
// storage may additionally expose element references to virtual addresses.
type OwnedArray struct{ array }

func ownedArray(data any) OwnedArray { return OwnedArray{array{data}} }

func OwnArray[T any](a []T) OwnedArray { return ownedArray(a) }

// Only fresh backing allocations can own GC callbacks. Empty and
// zero-width arrays can share an address with unrelated values.
func OwnedBacking(x any) any {
	switch a := x.(type) {
	case OwnedArray:
		v := a.value()
		if v.Len() != 0 && v.Type().Elem().Size() != 0 {
			return a.data
		}
	case ownedRecords:
		if len(a.Records) != 0 {
			return a.data
		}
	}
	return nil
}

// Preserve the length in the target's type so the callback can restore the
// slice without retaining a reference to the backing allocation.
func (a OwnedArray) FinalizerTarget() any { return a.address(a.value().Len()) }

// RestoreOwnedView recovers a full allocation after its weak key has been checked.
func RestoreOwnedView(a ArrayView) OwnedArray { return ownedArray(a.Elements()) }

func RestoreArray(ptr any) OwnedArray {
	v := reflect.ValueOf(ptr).Elem()
	return ownedArray(v.Slice(0, v.Len()).Interface())
}

type ElementOwner interface {
	ArrayView
	At(int) any
}

func (a OwnedArray) At(i int) any { return a.value().Index(i).Addr().Interface() }

// A first mutation takes ownership just like a slice view. Later writes
// reuse the cell, while loads of the array value still take a snapshot.
func BorrowArray[T any](dst *Slot) any {
	return borrowOwnedSlice(dst, dst.X.([]T), func(a []T) []T {
		return slices.Clip(slices.Clone(a))
	}, func(a []T) ArrayView { return OwnArray(a) })
}

func borrowOwnedSlice[T any](dst *Slot, src []T, clone func([]T) []T, makeView func([]T) ArrayView) any {
	a := clone(src)
	v := makeView(a)
	*dst = View(v)
	return v.Elements()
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
		var data any
		if !a.IsNil() {
			data = a.Slice3(0, n, n).Interface()
		}
		r[dst] = convertedElements(data, ptr, data != nil, func() any { return cloneArray(a, n).X })
	}
}

func convertedElements(data any, ptr, present bool, clone func() any) Slot {
	if ptr {
		if present {
			return Slot{X: newElementsView(data)}
		}
		return Slot{}
	}
	return Slot{X: clone()}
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

func ownedRecordsView(a []Slot) ArrayView { return ownedRecords{Records: a, data: a} }

func BorrowRecords(dst *Slot) any {
	return borrowOwnedSlice(dst, dst.X.([]Slot), Snapshot, ownedRecordsView)
}

func ConvertRecords(dst, src uint16, n int, ptr bool) func([]Slot) {
	return func(r []Slot) {
		a, _ := r[src].X.([]Slot)
		checkArrayLength(len(a), n)
		var data any
		if a != nil {
			data = a[:n:n]
		}
		r[dst] = convertedElements(data, ptr, data != nil, func() any { return Snapshot(a[:n]) })
	}
}

// FastElements exposes an existing backing slice when no detachment is needed.
func FastElements(dst *Slot, p *Slot, edit bool) bool {
	if p == nil {
		return false
	}
	if edit && p.Kind != ViewKind {
		return false
	}
	data, ok := arrayElements(*p)
	if !ok {
		return false
	}
	dst.X = data
	return true
}

func arrayElements(v Slot) (any, bool) {
	if view, ok := arrayView(v); ok {
		return view.Elements(), true
	}
	if v.Kind == ViewKind {
		return nil, false
	}
	return v.X, true
}

func arrayView(v Slot) (ArrayView, bool) {
	if v.Kind != ViewKind {
		return nil, false
	}
	av, ok := v.X.(ArrayView)
	return av, ok
}
