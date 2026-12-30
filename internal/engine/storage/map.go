package storage

import (
	"maps"

	"github.com/joeykchen/ixgo2/internal/vm"
)

type MapScalar interface{ int | float64 | bool | string }

// MapOutputs binds a batch to the caller's live registers. A nil key
// or value denotes an output the caller did not request.
type MapOutputs struct {
	OK         *Slot
	Key, Value *Slot
}

// MapLayout binds VM operations to the actual Go map type. Host and script
// code share the backing store until the public API requests a snapshot.
type MapLayout struct {
	Zero     any // typed nil for the native map boundary
	Make     func(int) any
	Bind     func(any) vm.Adapter
	Lookup   func(any, Slot) (Slot, bool)
	Put      func(any, Slot, Slot)
	Delete   func(any, Slot)
	Len      func(any) int
	Clear    func(any)
	Snapshot func(any) any
	// Range charges the executed body instructions and returns the remaining budget.
	Range func(any, MapOutputs, vm.ValueLoop, int) int
}

func MapOf[K MapScalar, V any]() MapLayout {
	// Call MapEntries directly so the operations and host adapters avoid capturing a helper.
	return MapLayout{
		Zero: map[K]V(nil),
		Make: func(n int) any { return make(map[K]V, n) },
		Lookup: func(x any, key Slot) (out Slot, ok bool) {
			v, ok := MapEntries[K, V](x)[unpackMapValue[K](&key)]
			putMapValue(&out, &v)
			return out, ok
		},
		Put: func(x any, key, value Slot) {
			MapPut(MapEntries[K, V](x), unpackMapValue[K](&key), unpackMapValue[V](&value))
		},
		Delete:   func(x any, key Slot) { delete(MapEntries[K, V](x), unpackMapValue[K](&key)) },
		Len:      func(x any) int { return len(MapEntries[K, V](x)) },
		Clear:    func(x any) { clear(MapEntries[K, V](x)) },
		Snapshot: func(x any) any { return maps.Clone(MapEntries[K, V](x)) },
		Range: func(x any, out MapOutputs, body vm.ValueLoop, left int) int {
			for k, v := range MapEntries[K, V](x) {
				out.OK.PutBool(true)
				if out.Key != nil {
					putMapValue(out.Key, &k)
				}
				if out.Value != nil {
					putMapValue(out.Value, &v)
				}
				body.Run(&left)
			}
			out.OK.PutBool(false)
			return left
		},
		Bind: func(x any) vm.Adapter {
			switch f := x.(type) {
			case func(map[K]V) int:
				return func(r []Slot, d, a, _ uint16) { r[d].PutInt(f(MapEntries[K, V](r[a].X))) }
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
	return x.(map[K]V)
}

// A nil map has no storage tag, just like a zero-initialized script map.
func MapSlot[K MapScalar, V any](kind int, m map[K]V) Slot {
	if m == nil {
		return Slot{}
	}
	return Slot{I: kind, X: m}
}

// Switch on the declared type so a value in map[K]any stays boxed,
// even when its dynamic type is a scalar or its value is nil.
//
//go:noinline
func unpackMapValue[T any](v *Slot) (out T) {
	switch p := any(&out).(type) {
	case *int:
		*p = v.I
	case *float64:
		*p = v.Float()
	case *bool:
		*p = v.Bool()
	case *string:
		*p = v.Text()
	case *any:
		*p = v.X
	default:
		panic("invalid map value")
	}
	return out
}

// Pass the address of the key or value so map[K]any stays boxed even
// for nil. Share one conversion across all layouts to limit Wasm size.
//
//go:noinline
func putMapValue(dst *Slot, src any) {
	switch p := src.(type) {
	case *int:
		*dst = vm.Integer(*p)
	case *float64:
		*dst = vm.Number(*p)
	case *bool:
		*dst = vm.Boolean(*p)
	case *string:
		*dst = vm.Str(*p)
	case *any:
		*dst = Slot{X: *p}
	default:
		panic("invalid map value")
	}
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
