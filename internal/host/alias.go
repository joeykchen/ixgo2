// Package host describes native call boundaries independently of VM storage.
package host

import (
	"cmp"
	"iter"
	"maps"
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

// Aliases owns the two-way index for one host call. All indexes refer
// to slots in the append-only entries slice, even after it grows.
type Aliases[T comparable] struct {
	entries          []entry[T]
	forward, reverse map[key]int
	byAddress        *[]nativeRange
}

// A whole container needs just one entry. Overlapping headers may need a
// separate copy span so that each element is written back exactly once.
type entry[T any] struct {
	Pair[T]
	write bool
}

// Stores visits the copy spans in registration order.
func (a *Aliases[T]) Stores(yield func(Pair[T]) bool) {
	for _, e := range a.entries {
		if e.write && !yield(e.Pair) {
			return
		}
	}
}

func (a *Aliases[T]) remember(p Pair[T], write bool) {
	if a.forward == nil {
		a.forward = make(map[key]int, cap(a.entries))
		a.reverse = make(map[key]int, cap(a.entries))
	}
	t := p.Native.Type()
	from, to := Key(p.Source, t), Key(p.Native, t)
	// Repeated views replace their metadata, but the first copy span
	// must retain its original owner.
	if !write {
		src, seen := a.forward[from]
		dst, found := a.reverse[to]
		if seen && found && src == dst && !a.entries[src].write {
			a.entries[src].Pair = p
			return
		}
	}
	a.forward[from] = len(a.entries)
	a.reverse[to] = len(a.entries)
	a.byAddress = nil
	a.entries = append(a.entries, entry[T]{p, write})
}

// Add registers a whole container with independent backing storage.
func (a *Aliases[T]) Add(src, dst reflect.Value, meta T) {
	a.remember(Pair[T]{src, dst, meta}, true)
}

func (a *Aliases[T]) Lookup(src reflect.Value, typ reflect.Type) (reflect.Value, bool) {
	if a.forward == nil {
		return reflect.Value{}, false
	}
	if id, ok := a.forward[Key(src, typ)]; ok {
		return a.entries[id].Native, true
	}
	if src.Kind() == reflect.Slice {
		for _, id := range a.reverse {
			p := a.entries[id].Pair
			if p.Native.Type() == typ {
				if v, ok := subview(p.Source, src, p.Native); ok {
					return v, true
				}
			}
		}
	}
	return reflect.Value{}, false
}

func (a *Aliases[T]) Original(v reflect.Value) (Pair[T], bool) {
	if a.reverse == nil || v.IsNil() {
		return Pair[T]{}, false
	}
	k := Key(v, v.Type())
	if id, ok := a.reverse[k]; ok {
		return a.entries[id].Pair, true
	}
	if v.Kind() != reflect.Slice {
		return Pair[T]{}, false
	}
	for id := range a.candidates(k) {
		p := a.entries[id].Pair
		if src, ok := subview(p.Native, v, p.Source); ok {
			return Pair[T]{src, v, p.Meta}, true
		}
	}
	return Pair[T]{}, false
}

type nativeRange struct {
	id           int
	addr, maxEnd uintptr
}

func (k key) end() uintptr {
	return k.addr + uintptr(k.capacity)*k.typ.Elem().Size()
}

// A shorter window may hide an earlier enclosing one. Keep the furthest
// end reached by each address-sorted prefix, including spare capacity.
func (a *Aliases[T]) indexRanges() {
	ranges := make([]nativeRange, 0, len(a.reverse))
	for k, id := range a.reverse {
		if k.typ.Kind() == reflect.Slice {
			ranges = append(ranges, nativeRange{id, k.addr, k.end()})
		}
	}
	slices.SortFunc(ranges, func(x, y nativeRange) int { return cmp.Compare(x.addr, y.addr) })
	for i := 1; i < len(ranges); i++ {
		ranges[i].maxEnd = max(ranges[i].maxEnd, ranges[i-1].maxEnd)
	}
	a.byAddress = &ranges
}

func (a *Aliases[T]) candidates(view key) iter.Seq[int] {
	return func(yield func(int) bool) {
		// Small batches are cheaper to scan directly.
		if len(a.reverse) < 32 {
			maps.Values(a.reverse)(yield)
			return
		}
		if a.byAddress == nil {
			a.indexRanges()
		}
		ranges, end := *a.byAddress, view.end()
		lo := sort.Search(len(ranges), func(i int) bool { return ranges[i].maxEnd >= end })
		for _, r := range ranges[lo:] {
			if r.addr > view.addr || !yield(r.id) {
				return
			}
		}
	}
}

// Element translates a pointer into a borrowed slice, including elements
// whose public type differs from their storage type.
func (a *Aliases[T]) Element(ptr reflect.Value) reflect.Value {
	if ptr.Kind() == reflect.Pointer && !ptr.IsNil() {
		for p := range a.Stores {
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
	index := delta / stride
	return int(index), delta%stride == 0 && index <= uintptr(base.Cap())
}

// CopyElements converts between a named scalar and its underlying type.
// The destination slice or array must hold every source element.
func CopyElements(dst, src reflect.Value) {
	elem := dst.Type().Elem()
	if elem == src.Type().Elem() {
		reflect.Copy(dst, src)
		return
	}
	// Resolve the destination operation once. The old conversion path made
	// the same capability checks for every element in the slice.
	kind := classifyElementCopy(elem)
	for j := range src.Len() {
		to, from := dst.Index(j), src.Index(j)
		switch kind {
		case copySigned:
			to.SetInt(from.Int())
		case copyUnsigned:
			to.SetUint(from.Uint())
		case copyString:
			to.SetString(from.String())
		case copyBool:
			to.SetBool(from.Bool())
		case copyFloat:
			to.SetFloat(from.Float())
		case copyComplex:
			to.SetComplex(from.Complex())
		default:
			to.Set(from.Convert(elem))
		}
	}
}

type elementCopyKind uint8

const (
	copyConvert elementCopyKind = iota
	copySigned
	copyUnsigned
	copyString
	copyBool
	copyFloat
	copyComplex
)

func classifyElementCopy(t reflect.Type) elementCopyKind {
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return copySigned
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return copyUnsigned
	case reflect.String:
		return copyString
	case reflect.Bool:
		return copyBool
	case reflect.Float64:
		return copyFloat
	case reflect.Complex64, reflect.Complex128:
		return copyComplex
	default:
		return copyConvert
	}
}
