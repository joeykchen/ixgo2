package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
)

func (v valueView) requireSettable() {
	if !v.canSet() {
		panic("reflect: cannot set unaddressable or private value")
	}
}

// Use the same register widths as ordinary script assignments.
func (v valueView) setScalar(want Kind, s Slot) {
	k := v.box.typ.Kind
	actual := k.StorageKind()
	if k.IsInteger() && k >= UintKind {
		actual = UintKind
	}
	if actual != want {
		panic("reflect: incompatible setter for " + v.typ().String())
	}
	switch {
	case k.Narrow():
		s.I = narrowInteger(s.I, k)
	case k == Float32Kind:
		s.F = float64(float32(s.F))
	case k == Complex64Kind:
		s = ComplexSlot(complex128(complex64(readComplex(&s))))
	}
	storage.Store(v.address, s)
}

func (q *querySet) bindSetters() {
	bind := func(name string, method any, set func(valueView, Slot)) {
		q.method(name, method, func(_ *Instance, r []Slot) {
			v := valueAt(r[0])
			v.requireSettable()
			set(v, r[1])
		})
	}
	bind("SetInt", reflect.Value.SetInt, func(v valueView, s Slot) {
		if v.address == nil {
			v.native.SetInt(int64(s.I))
			return
		}
		v.setScalar(Integer, Slot{I: s.I})
	})
	bind("SetUint", reflect.Value.SetUint, func(v valueView, s Slot) {
		if v.address == nil {
			v.native.SetUint(uint64(s.I))
			return
		}
		v.setScalar(UintKind, Slot{I: s.I})
	})
	bind("SetFloat", reflect.Value.SetFloat, func(v valueView, s Slot) {
		if v.address == nil {
			v.native.SetFloat(s.F)
			return
		}
		v.setScalar(Floating, Slot{F: s.F})
	})
	bind("SetComplex", reflect.Value.SetComplex, func(v valueView, s Slot) {
		if v.address == nil {
			v.native.SetComplex(readComplex(&s))
			return
		}
		v.setScalar(Complex128Kind, ComplexSlot(readComplex(&s)))
	})
	bind("SetBool", reflect.Value.SetBool, func(v valueView, s Slot) {
		if v.address == nil {
			v.native.SetBool(s.B)
			return
		}
		v.setScalar(Boolean, Slot{B: s.B})
	})
	bind("SetString", reflect.Value.SetString, func(v valueView, s Slot) {
		if v.address == nil {
			v.native.SetString(s.Text)
			return
		}
		v.setScalar(Text, Slot{Text: s.Text})
	})
	bind("SetBytes", reflect.Value.SetBytes, func(v valueView, s Slot) {
		if v.address == nil {
			v.native.SetBytes(sliceOf[byte](s.X))
			return
		}
		if v.box.typ.Kind != ByteSlice {
			panic("reflect.Value.SetBytes of non-byte slice")
		}
		storage.Store(v.address, Slot{X: s.X})
	})
	q.method("SetZero", reflect.Value.SetZero, func(_ *Instance, r []Slot) {
		v := valueAt(r[0])
		v.requireSettable()
		if v.address == nil {
			v.native.SetZero()
			return
		}
		t := v.box.typ
		storage.Store(v.address, t.Kind.ZeroSlot(t.Shape))
	})
	bind("SetLen", reflect.Value.SetLen, func(v valueView, s Slot) {
		if v.address == nil {
			v.native.SetLen(s.I)
			return
		}
		if !v.box.typ.Kind.IsSlice() {
			panic("reflect.Value.SetLen requires a slice")
		}
		storage.Store(v.address, Slot{X: v.sequence().Slice(0, s.I).Interface()})
	})
	bind("SetCap", reflect.Value.SetCap, func(v valueView, s Slot) {
		if v.address == nil {
			v.native.SetCap(s.I)
			return
		}
		if !v.box.typ.Kind.IsSlice() {
			panic("reflect.Value.SetCap requires a slice")
		}
		a := v.sequence()
		storage.Store(v.address, Slot{X: a.Slice3(0, a.Len(), s.I).Interface()})
	})
	bind("Grow", reflect.Value.Grow, func(v valueView, s Slot) { v.grow(s.I) })
}

func (v valueView) grow(n int) {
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
		// Grow preserves the old contents all the way through capacity,
		// but records in the new allocation must own their fields.
		b := v.box.typ.elementLayout().Make(a.Len(), a.Len()+n)
		storage.CopyRecords(b[:a.Cap()], v.sequenceSlots()[:a.Cap()])
		storage.Store(v.address, Slot{X: b})
		return
	}
	h := reflect.New(a.Type()).Elem()
	h.Set(a)
	h.Grow(n)
	storage.Store(v.address, Slot{X: h.Interface()})
}
