package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/reflectx"
)

// A nil set selects Value.Equal. DeepEqual follows references and breaks
// cycles only after the two values have passed their type and length checks.
type visitedPairs map[visitPair]bool

type visitPair struct {
	typ    Type
	x, y   any
	length int // Distinguish slices starting at the same element.
}

func (v valueView) identity() any {
	if v.box == nil {
		return v.native.Pointer()
	}
	raw := v.data()
	if v.box.typ.Kind == PointerKind {
		return pointerKey(raw)
	}
	return reflect.ValueOf(raw.X).Pointer()
}

func (seen visitedPairs) visited(a, b valueView, length int) bool {
	x, y := a.identity(), b.identity()
	if x == y {
		return true
	}
	pair := visitPair{a.typ(), x, y, length}
	if seen[pair] {
		return true
	}
	seen[pair] = true
	return false
}

func (v valueView) concrete() valueView {
	if v.kind() == reflect.Interface {
		return v.elem()
	}
	return v
}

func (seen visitedPairs) equal(a, b valueView) bool {
	// Value.Equal unwraps interfaces before comparing validity. DeepEqual
	// must first distinguish a missing map key from a present nil interface.
	if seen == nil {
		a, b = a.concrete(), b.concrete()
	}
	if !a.valid() || !b.valid() {
		return a.valid() == b.valid()
	}
	if a.typ() != b.typ() {
		return false
	}
	if a.holdsReflectValue() {
		return b.holdsReflectValue() && a.data().X == b.data().X
	}
	kind := a.kind()
	if seen == nil {
		// Value.Equal stops at the first unequal field or element, even
		// if a later one would panic. Empty arrays have no element to visit.
		switch kind {
		case reflect.Pointer:
			return a.identity() == b.identity()
		case reflect.Array:
			if a.length() != 0 || a.typ().Comparable() {
				break
			}
			fallthrough
		case reflect.Slice, reflect.Map, reflect.Func:
			panic("reflect.Value.Equal: values of type " + a.typ().String() + " are not comparable")
		}
	}
	switch kind {
	case reflect.Interface:
		return seen.equal(a.elem(), b.elem())
	case reflect.Pointer, reflect.Map, reflect.Slice:
		return seen.reference(a, b, kind)
	case reflect.Struct, reflect.Array:
		return seen.aggregate(a, b, kind)
	case reflect.Func:
		return a.nilValue() && b.nilValue()
	}
	if a.box != nil && b.box != nil && a.box.typ.Key != nil {
		key := a.box.typ.Key
		return key(a.data()) == key(b.data())
	}
	return a.read().Equal(b.read())
}

func (seen visitedPairs) reference(a, b valueView, kind reflect.Kind) bool {
	if x, y := a.nilValue(), b.nilValue(); x || y {
		return x == y
	}
	length := 0
	if kind != reflect.Pointer {
		length = a.length()
		if length != b.length() {
			return false
		}
	}
	if seen.visited(a, b, length) {
		return true
	}
	switch kind {
	case reflect.Pointer:
		return seen.equal(a.elem(), b.elem())
	case reflect.Map:
		it := a.mapRange()
		for it.next() {
			if !seen.equal(it.current(false), b.mapIndex(it.current(true))) {
				return false
			}
		}
		return true
	}
	return seen.aggregate(a, b, kind)
}

func (seen visitedPairs) aggregate(a, b valueView, kind reflect.Kind) bool {
	// Native interface elements may contain script boxes. Compare the
	// script values instead of their private backing representation.
	if a.box == nil && b.box == nil && a.native.CanInterface() && b.native.CanInterface() {
		t := a.native.Type()
		if kind == reflect.Slice {
			t = t.Elem()
		}
		if !containsInterface(t) {
			if seen == nil {
				return a.native.Equal(b.native)
			}
			return reflect.DeepEqual(a.native.Interface(), b.native.Interface())
		}
	}
	if kind == reflect.Struct {
		for i := range reflectx.NumField(a.typ()) {
			if !seen.equal(a.field(i), b.field(i)) {
				return false
			}
		}
		return true
	}
	for i := range a.length() {
		if !seen.equal(a.index(i), b.index(i)) {
			return false
		}
	}
	return true
}
