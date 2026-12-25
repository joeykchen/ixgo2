package storage

import (
	"hash/maphash"
	"slices"
	"unsafe"
	"weak"
)

// WeakTarget recovers a pointer or a view if its backing storage is still live.
type WeakTarget interface{ Strong() any }

// A slice-to-array conversion creates a temporary wrapper. Keep the weak
// reference to its original first element and the checked array extent.
// A negative extent denotes a direct pointer.
type weakCell[T any] struct {
	ptr    weak.Pointer[T]
	extent int
}

func Weaken[T any](x any) WeakTarget {
	if p, ok := x.(*T); ok {
		return weakCell[T]{weak.Make(p), -1}
	}
	a := x.([]T)
	return weakCell[T]{weak.Make(unsafe.SliceData(a)), len(a)}
}

func (p weakCell[T]) Strong() any {
	v := p.ptr.Value()
	if v == nil {
		return nil
	}
	if p.extent < 0 {
		return v
	}
	// v pins precisely the same backing allocation. Never expose spare capacity.
	a := unsafe.Slice(v, p.extent)
	if r, ok := any(a).([]Slot); ok {
		return NewView(Records(r))
	}
	return NewView(Array[T](a))
}

type uniqueHash struct {
	typ  int
	hash uint64
}

type weakSlot struct {
	root   WeakTarget
	offset int
}

func (s weakSlot) value() Slot {
	return Slot{X: s.root.Strong(), I: s.offset}
}

// InternPool keeps a weak index of canonical cells, separated by script type.
// A hash retains neither a native key nor the wrapper that owns it.
type InternPool struct {
	key       func(Slot) any
	weaken    func(any) WeakTarget
	seed      maphash.Seed
	slots     map[uniqueHash][]weakSlot
	remaining int
}

func NewInternPool(key func(Slot) any, weaken func(any) WeakTarget) *InternPool {
	return &InternPool{key: key, weaken: weaken, seed: maphash.MakeSeed(), slots: make(map[uniqueHash][]weakSlot)}
}

func (p *InternPool) Find(typ int, key any) Slot {
	sum := uniqueHash{typ, maphash.Comparable(p.seed, key)}
	for _, ref := range p.slots[sum] {
		if v := ref.value(); v.X != nil && p.key(v) == key {
			return v
		}
	}
	return Slot{}
}

func (p *InternPool) Add(typ int, key any, ptr Slot) {
	if p.remaining == 0 {
		p.sweep()
	}
	p.remaining--
	sum := uniqueHash{typ, maphash.Comparable(p.seed, key)}
	p.slots[sum] = append(p.slots[sum], weakSlot{p.weaken(ptr.X), ptr.I})
}

// Charge sweeps to insertions. Whole-record assignment can replace a
// live wrapper's native pointer without calling its binding.
func (p *InternPool) sweep() {
	for k, refs := range p.slots {
		refs = slices.DeleteFunc(refs, func(w weakSlot) bool {
			v := w.value()
			return v.X == nil || maphash.Comparable(p.seed, p.key(v)) != k.hash
		})
		if len(refs) == 0 {
			delete(p.slots, k)
		} else {
			p.slots[k] = refs
		}
	}
	p.remaining = max(64, len(p.slots))
}
