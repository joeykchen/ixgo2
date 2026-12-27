package host

import (
	"cmp"
	"reflect"
	"slices"
)

// Window requests a translated slice of Type. A zero Meta leaves the
// source in place unless it overlaps another window requiring translation.
type Window[T any] struct {
	Source reflect.Value
	Type   reflect.Type
	Meta   T
	Target *reflect.Value
}

func (w Window[T]) start() uintptr { return w.Source.Pointer() }

func (w Window[T]) end() uintptr {
	return w.start() + uintptr(w.Source.Cap())*max(w.Source.Type().Elem().Size(), 1)
}

// Borrow prepares argument windows, sorting them in place.
func (a *Aliases[T]) Borrow(windows []Window[T]) {
	a.translate(windows, false, nil)
}

// Return translates new host slices in reverse. Check runs before allocating
// the full extent of each connected group of windows.
func (a *Aliases[T]) Return(windows []Window[T], check func(T, int)) {
	a.translate(windows, true, check)
}

// Include capacity, since disjoint lengths can alias through append.
// Addresses only order live views and never construct pointers.
func (a *Aliases[T]) translate(windows []Window[T], reverse bool, check func(T, int)) {
	slices.SortFunc(windows, func(a, b Window[T]) int { return cmp.Compare(a.start(), b.start()) })
	// Count active starting addresses, leaving room for one copy span.
	// Many windows may refer to the same slice or need no translation.
	var zero T
	active := 0
	var last uintptr
	for _, w := range windows {
		if w.Meta != zero && (active == 0 || w.start() != last) {
			active++
			last = w.start()
		}
	}
	if active > 0 {
		a.entries = slices.Grow(a.entries, active+1)
	}
	a.translateSorted(windows, reverse, check)
}

func (a *Aliases[T]) translateSorted(windows []Window[T], reverse bool, check func(T, int)) {
	var zero T
	for len(windows) > 0 {
		first := windows[0]
		end, meta := first.end(), first.Meta
		count := 1
		for count < len(windows) {
			w := windows[count]
			if w.start() >= end {
				break
			}
			if w.Type != first.Type || w.Source.Type() != first.Source.Type() {
				// Different layouts can interleave by address. Only this case
				// needs a second pass, with one sorted run per type pair.
				for _, group := range splitLayouts(windows) {
					a.translateSorted(group, reverse, check)
				}
				return
			}
			end = max(end, w.end())
			if meta == zero {
				meta = w.Meta
			}
			count++
		}
		if meta != zero {
			start := first.start()
			stride := max(first.Source.Type().Elem().Size(), 1)
			size := int((end - start) / stride)
			if check != nil {
				check(meta, size)
			}
			dst := reflect.MakeSlice(first.Type, size, size)
			a.share(windows[:count], dst, start, stride, meta, reverse)
		}
		windows = windows[count:]
	}
}

// Preserve the order of first appearance for deterministic write-back.
func splitLayouts[T any](windows []Window[T]) [][]Window[T] {
	type layout struct{ src, dst reflect.Type }
	index := make(map[layout]int)
	var groups [][]Window[T]
	for _, w := range windows {
		key := layout{w.Source.Type(), w.Type}
		i, ok := index[key]
		if !ok {
			i = len(groups)
			index[key] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], w)
	}
	return groups
}

func (a *Aliases[T]) share(group []Window[T], data reflect.Value, start, stride uintptr, fallback T, reverse bool) {
	// The group allocation already has a full-length, full-capacity
	// header. Only proper subviews need a new one.
	view := func(start, end, limit int) reflect.Value {
		if start == 0 && end == data.Len() {
			return data
		}
		return data.Slice3(start, end, limit)
	}
	var zero T
	filled := 0
	for _, w := range group {
		src := w.Source
		offset := int((src.Pointer() - start) / stride)
		limit := offset + src.Cap()
		dst := view(offset, offset+src.Len(), limit)
		if w.Target != nil {
			*w.Target = dst
		}
		if w.Meta == zero {
			w.Meta = fallback
		}
		pair := func(from, to reflect.Value) Pair[T] {
			if reverse {
				from, to = to, from
			}
			return Pair[T]{from, to, w.Meta}
		}
		// An addressable header may be replaced before write-back. In
		// that case the copy span must retain its own slice header.
		whole := offset == filled && src.Len() == src.Cap() && limit > filled && !src.CanAddr()
		a.remember(pair(src, dst), whole)
		if limit > filled && !whole {
			tail := src.Slice(filled-offset, src.Cap())
			span := pair(tail, view(filled, limit, limit))
			a.entries = append(a.entries, entry[T]{span, true})
		}
		filled = max(filled, limit)
	}
}
