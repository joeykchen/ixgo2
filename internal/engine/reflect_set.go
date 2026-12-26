package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
)

func (v valueView) nativeSetter() (reflect.Value, bool) {
	v.requireSettable()
	if v.address == nil {
		return v.native, true
	}
	return reflect.Value{}, false
}

func bindSetter[T any](q *querySet, name string, want Kind, set func(reflect.Value, T), arg func(Slot) T) {
	q.method(name, set, func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		if native, ok := v.nativeSetter(); ok {
			set(native, arg(r[1]))
			return
		}
		k := v.box.typ.Kind
		actual := k.StorageKind()
		if k.IsInteger() && k >= UintKind {
			actual = UintKind
		}
		if actual != want {
			panic(&reflect.ValueError{Method: "reflect.Value." + name, Kind: v.kind()})
		}
		storage.Store(v.address, k.setterSlot(r[1]))
	})
}

// Only transfer the argument's active component. Script variables retain
// their declared width even when a setter accepts a wider input.
func (k Kind) setterSlot(s Slot) Slot {
	switch {
	case k.Narrow():
		return Slot{I: narrowInteger(s.I, k)}
	case k.IsInteger():
		return Slot{I: s.I}
	case k == Float32Kind:
		return Slot{F: float64(float32(s.F))}
	case k == Floating:
		return Slot{F: s.F}
	case k == Complex64Kind:
		return ComplexSlot(complex128(complex64(readComplex(&s))))
	case k == Complex128Kind:
		return ComplexSlot(readComplex(&s))
	case k == Boolean:
		return Slot{B: s.B}
	case k == Text:
		return Slot{Text: s.Text}
	case k == ByteSlice:
		return Slot{X: s.X}
	}
	panic("reflect: unsupported setter")
}

func (q *querySet) bindSetters() {
	bindSetter(q, "SetInt", Integer, reflect.Value.SetInt, func(s Slot) int64 { return int64(s.I) })
	bindSetter(q, "SetUint", UintKind, reflect.Value.SetUint, func(s Slot) uint64 { return uint64(s.I) })
	bindSetter(q, "SetFloat", Floating, reflect.Value.SetFloat, func(s Slot) float64 { return s.F })
	bindSetter(q, "SetComplex", Complex128Kind, reflect.Value.SetComplex, func(s Slot) complex128 { return readComplex(&s) })
	bindSetter(q, "SetBool", Boolean, reflect.Value.SetBool, func(s Slot) bool { return s.B })
	bindSetter(q, "SetString", Text, reflect.Value.SetString, func(s Slot) string { return s.Text })
	bindSetter(q, "SetBytes", ByteSlice, reflect.Value.SetBytes, func(s Slot) []byte { return sliceOf[byte](s.X) })
	q.method("SetZero", reflect.Value.SetZero, func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		if native, ok := v.nativeSetter(); ok {
			native.SetZero()
			return
		}
		t := v.box.typ
		storage.Store(v.address, t.Kind.ZeroSlot(t.Shape))
	})
	resize := func(name string, set func(reflect.Value, int), slice func(reflect.Value, int) reflect.Value) {
		q.method(name, set, func(_ *Instance, r []Slot) {
			v, n := valueAt(r[0]), r[1].I
			if native, ok := v.nativeSetter(); ok {
				set(native, n)
				return
			}
			if !v.box.typ.Kind.IsSlice() {
				panic(&reflect.ValueError{Method: "reflect.Value." + name, Kind: v.kind()})
			}
			storage.Store(v.address, Slot{X: slice(v.sequence(), n).Interface()})
		})
	}
	resize("SetLen", reflect.Value.SetLen, func(a reflect.Value, n int) reflect.Value { return a.Slice(0, n) })
	resize("SetCap", reflect.Value.SetCap, func(a reflect.Value, n int) reflect.Value { return a.Slice3(0, a.Len(), n) })
	q.method("Grow", reflect.Value.Grow, func(_ *Instance, r []Slot) { valueAt(r[0]).grow(r[1].I) })
}

func (v valueView) grow(n int) {
	v.requireSettable()
	if n < 0 {
		panic("reflect.Value.Grow: negative len")
	}
	if v.kind() != reflect.Slice {
		panic("reflect.Value.Grow requires a slice")
	}
	a := v.sequence()
	if n <= a.Cap()-a.Len() {
		return
	}
	checkReflectedSize(v.typ(), a.Len()+n)
	if v.address == nil {
		a.Grow(n)
		return
	}
	if v.box.typ.Kind.RecordSequence() {
		b := v.box.typ.elementLayout().Grow(a.Interface().([]Slot), n)
		storage.Store(v.address, Slot{X: b})
		return
	}
	h := reflect.New(a.Type()).Elem()
	h.Set(a)
	h.Grow(n)
	storage.Store(v.address, Slot{X: h.Interface()})
}
