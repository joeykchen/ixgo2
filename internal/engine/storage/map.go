package storage

import (
	"maps"
	"reflect"

	"github.com/joeykchen/ixgo2/internal/vm"
)

type MapScalar interface{ int | float64 | bool | string }

type MapLayout struct {
	Type reflect.Type
	Make func(int) any
	Bind func(any) vm.Adapter
}

func MapOf[K MapScalar, V any]() MapLayout {
	return MapLayout{
		Type: reflect.TypeFor[sharedMap[K, V]](),
		Make: func(n int) any { return make(sharedMap[K, V], n) },
		Bind: func(x any) vm.Adapter {
			switch f := x.(type) {
			case func(map[K]V) int:
				return func(r []Slot, d, a, _ uint16) { r[d].I = f(MapEntries[K, V](r[a].X)) }
			case func(map[K]V):
				return func(r []Slot, _, a, _ uint16) { f(MapEntries[K, V](r[a].X)) }
			}
			return nil
		},
	}
}

func MapEntries[K MapScalar, V any](x any) map[K]V {
	if x == nil {
		return nil
	}
	return x.(sharedMap[K, V])
}

// A nil map has no storage tag, just like a zero-initialized script map.
func MapSlot[K MapScalar, V any](kind int, m map[K]V) Slot {
	if m == nil {
		return Slot{}
	}
	return Slot{I: kind, X: sharedMap[K, V](m)}
}

// LiveMap shares a scalar-keyed map with a host call. Snapshot detaches
// the backing map only when exporting a script value to Go.
type LiveMap interface {
	Lookup(Slot) (Slot, bool)
	Put(Slot, Slot)
	Delete(Slot)
	Len() int
	Clear()
	Range([]Slot, vm.Instruction, []vm.Instruction)
	Snapshot() any
}

type sharedMap[K MapScalar, V any] map[K]V

// Switch on the declared type so a value in map[K]any stays boxed,
// even when its dynamic type is a scalar or its value is nil.
func unpackMapValue[T any](v Slot) (out T) {
	switch p := any(&out).(type) {
	case *int:
		*p = v.I
	case *float64:
		*p = v.F
	case *bool:
		*p = v.B
	case *string:
		*p = v.Text
	case *any:
		*p = v.X
	default:
		panic("invalid map value")
	}
	return out
}

func packMapValue[T any](v T) Slot {
	switch p := any(&v).(type) {
	case *int:
		return vm.Integer(*p)
	case *float64:
		return vm.Number(*p)
	case *bool:
		return vm.Boolean(*p)
	case *string:
		return vm.Str(*p)
	case *any:
		return Slot{X: *p}
	}
	panic("invalid map value")
}

func (m sharedMap[K, V]) Lookup(raw Slot) (Slot, bool) {
	v, ok := m[unpackMapValue[K](raw)]
	return packMapValue(v), ok
}

func (m sharedMap[K, V]) Put(raw, value Slot) {
	MapPut(m, unpackMapValue[K](raw), unpackMapValue[V](value))
}

// Script maps and shared host maps use the same growth bound.
// An existing entry can still be replaced at the limit.
func MapPut[K comparable, V any](m map[K]V, key K, value V) {
	if len(m) >= MaxElements {
		if _, ok := m[key]; !ok {
			panic("map length exceeds limit")
		}
	}
	m[key] = value
}

func (m sharedMap[K, V]) Delete(raw Slot) { delete(m, unpackMapValue[K](raw)) }
func (m sharedMap[K, V]) Len() int        { return len(m) }
func (m sharedMap[K, V]) Clear()          { clear(m) }
func (m sharedMap[K, V]) Snapshot() any   { return maps.Clone(map[K]V(m)) }

// Range executes a fixed-cost body for each element of an unmodified map.
func (m sharedMap[K, V]) Range(r []Slot, next vm.Instruction, body []vm.Instruction) {
	for k, v := range m {
		r[next.D].B = true
		if next.B > 0 {
			r[next.D+1] = packMapValue(k)
		}
		if next.B > 1 {
			r[next.D+2] = packMapValue(v)
		}
		n := len(body)
		vm.RunValues(body, r, 0, &n, nil, nil, nil, nil)
	}
	r[next.D].B = false
}
