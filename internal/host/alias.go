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
				if v, ok := translateSubview(p, src, true); ok {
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
	k := Key(v, v.Type())
	if p, ok := a.reverse[k]; ok || v.Kind() != reflect.Slice {
		return p, ok
	}
	for p := range a.candidates(k) {
		if src, ok := translateSubview(p, v, false); ok {
			return Pair[T]{src, v, p.Meta}, true
		}
	}
	return Pair[T]{}, false
}

func translateSubview[T any](p Pair[T], view reflect.Value, source bool) (reflect.Value, bool) {
	base, other := p.Native, p.Source
	if source {
		base, other = p.Source, p.Native
	}
	return subview(base, view, other)
}

type nativeRange struct {
	key
	maxEnd uintptr
}

func (k key) end() uintptr {
	return k.addr + uintptr(k.capacity)*k.typ.Elem().Size()
}

// A shorter window may hide an earlier enclosing one. Keep the furthest
// end reached by each address-sorted prefix, including spare capacity.
func (a *Aliases[T]) indexRanges() {
	ranges := make([]nativeRange, 0, len(a.reverse))
	for k := range a.reverse {
		if k.typ.Kind() == reflect.Slice {
			ranges = append(ranges, nativeRange{k, k.end()})
		}
	}
	slices.SortFunc(ranges, func(x, y nativeRange) int { return cmp.Compare(x.addr, y.addr) })
	for i := 1; i < len(ranges); i++ {
		ranges[i].maxEnd = max(ranges[i].maxEnd, ranges[i-1].maxEnd)
	}
	a.byAddress = &ranges
}

func (a *Aliases[T]) candidates(view key) iter.Seq[Pair[T]] {
	return func(yield func(Pair[T]) bool) {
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
			if r.addr > view.addr || !yield(a.reverse[r.key]) {
				return
			}
		}
	}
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
