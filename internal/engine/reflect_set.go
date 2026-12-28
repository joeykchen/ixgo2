package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func (v valueView) nativeSetter() (reflect.Value, bool) {
	v.requireSettable()
	if v.address == nil {
		return v.native, true
	}
	return reflect.Value{}, false
}

func (v valueView) store(slot Slot) {
	storage.Store(v.address, slot)
}

func bindSetter[T any](q *querySet, name string, want Kind, set func(reflect.Value, T), arg func(Slot) T) {
	q.method(name, reflect.TypeOf(set), func(_ *Instance, r []Slot) {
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
		v.store(k.setterSlot(r[1]))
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
		return vm.Number(float64(float32(s.Float())))
	case k == Floating:
		return vm.Number(s.Float())
	case k == Complex64Kind:
		return vm.Complex(complex128(complex64(s.Complex())))
	case k == Complex128Kind:
		return vm.Complex(s.Complex())
	case k == Boolean:
		return vm.Boolean(s.Bool())
	case k == Text:
		return vm.Str(s.Text())
	case k == ByteSlice:
		return Slot{X: s.X}
	}
	panic("reflect: unsupported setter")
}

func (q *querySet) bindSetters() {
	bindSetter(q, "SetInt", Integer, reflect.Value.SetInt, func(s Slot) int64 { return int64(s.I) })
	bindSetter(q, "SetUint", UintKind, reflect.Value.SetUint, func(s Slot) uint64 { return uint64(s.I) })
	bindSetter(q, "SetFloat", Floating, reflect.Value.SetFloat, func(s Slot) float64 { return s.Float() })
	bindSetter(q, "SetComplex", Complex128Kind, reflect.Value.SetComplex, func(s Slot) complex128 { return s.Complex() })
	bindSetter(q, "SetBool", Boolean, reflect.Value.SetBool, func(s Slot) bool { return s.Bool() })
	bindSetter(q, "SetString", Text, reflect.Value.SetString, func(s Slot) string { return s.Text() })
	bindSetter(q, "SetBytes", ByteSlice, reflect.Value.SetBytes, func(s Slot) []byte { return sliceOf[byte](s.X) })
	q.method("SetZero", reflect.TypeOf(reflect.Value.SetZero), func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		if native, ok := v.nativeSetter(); ok {
			native.SetZero()
			return
		}
		t := v.box.typ
		v.store(t.Kind.ZeroSlot(t.Shape))
	})
	resize := func(name string, set func(reflect.Value, int), slice func(reflect.Value, int) reflect.Value) {
		q.method(name, reflect.TypeOf(set), func(_ *Instance, r []Slot) {
			v, n := valueAt(r[0]), r[1].I
			if native, ok := v.nativeSetter(); ok {
				set(native, n)
				return
			}
			if !v.box.typ.Kind.IsSlice() {
				panic(&reflect.ValueError{Method: "reflect.Value." + name, Kind: v.kind()})
			}
			v.store(Slot{X: slice(v.sequence(), n).Interface()})
		})
	}
	resize("SetLen", reflect.Value.SetLen, func(a reflect.Value, n int) reflect.Value { return a.Slice(0, n) })
	resize("SetCap", reflect.Value.SetCap, func(a reflect.Value, n int) reflect.Value { return a.Slice3(0, a.Len(), n) })
	q.method("Grow", reflect.TypeOf(reflect.Value.Grow), func(_ *Instance, r []Slot) { valueAt(r[0]).grow(r[1].I) })
}

func (v valueView) grow(n int) {
	_, native := v.nativeSetter()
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
	if native {
		a.Grow(n)
		return
	}
	if v.box.typ.Kind.RecordSequence() {
		b := v.box.typ.elementLayout().Grow(a.Interface().([]Slot), n)
		v.store(Slot{X: b})
		return
	}
	h := reflect.New(a.Type()).Elem()
	h.Set(a)
	h.Grow(n)
	v.store(Slot{X: h.Interface()})
}
