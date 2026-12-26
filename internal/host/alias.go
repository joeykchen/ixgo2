// Package host describes native call boundaries independently of VM storage.
package host

import (
	"cmp"
	"reflect"
	"slices"
	"sort"
)

// Keys identify live containers within a call. A backing array may have
// several headers or be translated into several native types.
type key struct {
	typ              reflect.Type
	addr             uintptr
	length, capacity int
}

func Key(v reflect.Value, typ reflect.Type) key {
	id := key{typ: typ, addr: v.Pointer()}
	if v.Kind() == reflect.Slice {
		id.length, id.capacity = v.Len(), v.Cap()
	}
	return id
}

// Pair associates a source container with its host representation.
type Pair[T any] struct {
	Source, Native reflect.Value
	Meta           T
}

// Aliases owns the two-way index for one host call. Stores covers each
// element once, even if the index contains several overlapping headers.
type Aliases[T comparable] struct {
	Stores    []Pair[T]
	forward   map[key]reflect.Value
	reverse   map[key]Pair[T]
	byAddress *[]nativeRange
}

func (a *Aliases[T]) remember(p Pair[T]) {
	if a.forward == nil {
		a.forward = make(map[key]reflect.Value)
		a.reverse = make(map[key]Pair[T])
	}
	t := p.Native.Type()
	a.forward[Key(p.Source, t)] = p.Native
	a.reverse[Key(p.Native, t)] = p
	a.byAddress = nil
}

// Add registers a whole container with independent backing storage.
func (a *Aliases[T]) Add(src, dst reflect.Value, meta T) {
	p := Pair[T]{src, dst, meta}
	a.remember(p)
	a.Stores = append(a.Stores, p)
}

func (a *Aliases[T]) Lookup(src reflect.Value, typ reflect.Type) (reflect.Value, bool) {
	if a.forward == nil {
		return reflect.Value{}, false
	}
	dst, ok := a.forward[Key(src, typ)]
	if !ok && src.Kind() == reflect.Slice {
		for _, p := range a.reverse {
			if p.Native.Type() == typ {
				if v, ok := subview(p.Source, src, p.Native); ok {
					return v, true
				}
			}
		}
	}
	return dst, ok
}

func (a *Aliases[T]) Original(v reflect.Value) (Pair[T], bool) {
	if a.reverse == nil || v.IsNil() {
		return Pair[T]{}, false
	}
	if p, ok := a.reverse[Key(v, v.Type())]; ok {
		return p, true
	}
	if v.Kind() != reflect.Slice {
		return Pair[T]{}, false
	}
	// Keep small calls and exact matches free of index construction.
	if len(a.reverse) < 32 {
		for _, p := range a.reverse {
			if src, ok := subview(p.Native, v, p.Source); ok {
				return Pair[T]{src, v, p.Meta}, true
			}
		}
	} else {
		for _, r := range a.candidates(v) {
			p := a.reverse[r.key]
			if src, ok := subview(p.Native, v, p.Source); ok {
				return Pair[T]{src, v, p.Meta}, true
			}
		}
	}
	return Pair[T]{}, false
}

type nativeRange struct {
	key
	maxEnd uintptr
}

// Sort by address once per batch of returned subviews. A shorter window
// can hide an earlier enclosing window, so keep the furthest end reached
// by each prefix. Capacity includes the elements reachable through append.
func (a *Aliases[T]) candidates(v reflect.Value) []nativeRange {
	if a.byAddress == nil {
		ranges := make([]nativeRange, 0, len(a.reverse))
		for k := range a.reverse {
			if k.typ.Kind() == reflect.Slice {
				ranges = append(ranges, nativeRange{key: k})
			}
		}
		slices.SortFunc(ranges, func(x, y nativeRange) int { return cmp.Compare(x.addr, y.addr) })
		var end uintptr
		for i, r := range ranges {
			end = max(end, r.addr+uintptr(r.capacity)*r.typ.Elem().Size())
			ranges[i].maxEnd = end
		}
		a.byAddress = &ranges
	}
	ranges := *a.byAddress
	start := v.Pointer()
	end := start + uintptr(v.Cap())*v.Type().Elem().Size()
	lo := sort.Search(len(ranges), func(i int) bool { return ranges[i].maxEnd >= end })
	hi := sort.Search(len(ranges), func(i int) bool { return ranges[i].addr > start })
	if lo >= hi {
		return nil
	}
	return ranges[lo:hi]
}

// Element translates a pointer into a borrowed slice, including elements
// whose public type differs from their storage type.
func (a *Aliases[T]) Element(ptr reflect.Value) reflect.Value {
	if ptr.Kind() == reflect.Pointer && !ptr.IsNil() {
		for _, p := range a.Stores {
			src := p.Source
			if src.Kind() == reflect.Slice && src.Type().Elem() == ptr.Type().Elem() {
				if index, ok := elementOffset(src, ptr); ok && index < src.Len() {
					return p.Native.Index(index).Addr()
				}
			}
		}
	}
	return reflect.Value{}
}

// A callback or a decoder may replace a slice header with a subview.
func subview(base, view, other reflect.Value) (reflect.Value, bool) {
	if base.Type() != view.Type() || view.IsNil() {
		return reflect.Value{}, false
	}
	at, ok := elementOffset(base, view)
	if !ok || view.Cap() > min(base.Cap(), other.Cap())-at {
		return reflect.Value{}, false
	}
	return other.Slice3(at, at+view.Len(), at+view.Cap()), true
}

func elementOffset(base, ptr reflect.Value) (int, bool) {
	stride := base.Type().Elem().Size()
	if stride == 0 || ptr.Pointer() < base.Pointer() {
		return 0, false
	}
	delta := ptr.Pointer() - base.Pointer()
	return int(delta / stride), delta%stride == 0 && delta/stride <= uintptr(base.Cap())
}

// CopyElements converts between a named scalar and its underlying type.
// The destination slice or array must hold every source element.
func CopyElements(dst, src reflect.Value) {
	elem := dst.Type().Elem()
	if elem == src.Type().Elem() {
		reflect.Copy(dst, src)
		return
	}
	// Avoid a temporary box per scalar. Keep float32 on Convert to
	// preserve signaling NaNs without an intermediate float64.
	for j := range src.Len() {
		to, from := dst.Index(j), src.Index(j)
		switch {
		case to.CanInt():
			to.SetInt(from.Int())
		case to.CanUint():
			to.SetUint(from.Uint())
		case to.Kind() == reflect.String:
			to.SetString(from.String())
		case to.Kind() == reflect.Bool:
			to.SetBool(from.Bool())
		case to.Kind() == reflect.Float64:
			to.SetFloat(from.Float())
		case to.CanComplex():
			to.SetComplex(from.Complex())
		default:
			to.Set(from.Convert(elem))
		}
	}
}
