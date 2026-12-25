package engine

import (
	"reflect"

	"github.com/joeykchen/ixgo2/internal/reflectx"
)

// A nil set selects Go equality. DeepEqual follows references and breaks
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
	if seen == nil && !a.typ().Comparable() {
		panic("reflect.Value.Equal: values of type " + a.typ().String() + " are not comparable")
	}
	switch a.kind() {
	case reflect.Interface:
		return seen.equal(a.elem(), b.elem())
	case reflect.Pointer:
		if seen == nil {
			return a.identity() == b.identity()
		}
		if x, y := a.nilValue(), b.nilValue(); x || y {
			return x == y
		}
		return seen.visited(a, b, 0) || seen.equal(a.elem(), b.elem())
	case reflect.Slice, reflect.Map:
		if x, y := a.nilValue(), b.nilValue(); x || y {
			return x == y
		}
		length := a.length()
		if length != b.length() {
			return false
		}
		if seen.visited(a, b, length) {
			return true
		}
		if a.kind() == reflect.Map {
			it := a.mapRange()
			for it.next() {
				if !seen.equal(it.current(false), b.mapIndex(it.current(true))) {
					return false
				}
			}
			return true
		}
		fallthrough
	case reflect.Array:
		if a.box == nil && b.box == nil && a.native.Type().Elem().Kind() != reflect.Interface && a.native.CanInterface() && b.native.CanInterface() {
			if seen == nil {
				return a.native.Equal(b.native)
			}
			return reflect.DeepEqual(a.native.Interface(), b.native.Interface())
		}
		for i := range a.length() {
			if !seen.equal(a.index(i), b.index(i)) {
				return false
			}
		}
		return true
	case reflect.Struct:
		if a.box == nil && b.box == nil {
			if seen == nil {
				return a.native.Equal(b.native)
			}
			return reflect.DeepEqual(a.native.Interface(), b.native.Interface())
		}
		for i := range reflectx.NumField(a.typ()) {
			if seen == nil && reflectx.FieldAt(a.typ(), i).Name == "_" {
				continue
			}
			if !seen.equal(a.field(i), b.field(i)) {
				return false
			}
		}
		return true
	case reflect.Func:
		return a.nilValue() && b.nilValue()
	}
	if a.box != nil && b.box != nil && a.box.typ.Key != nil {
		key := a.box.typ.Key
		return key(a.data()) == key(b.data())
	}
	return a.read().Equal(b.read())
}
