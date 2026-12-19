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

// InternPool keeps a weak index of canonical slots, separated by script type.
// Only the hash survives when the slot and its comparable key die.
type InternPool struct {
	key       func(*Slot) any
	seed      maphash.Seed
	slots     map[uniqueHash][]weak.Pointer[Slot]
	remaining int
}

func NewInternPool(key func(*Slot) any) *InternPool {
	return &InternPool{key: key, seed: maphash.MakeSeed(), slots: make(map[uniqueHash][]weak.Pointer[Slot])}
}

// Insert returns the existing live slot for a duplicate or nil after insertion.
func (p *InternPool) Insert(typ int, ptr *Slot) *Slot {
	key := p.key(ptr)
	sum := uniqueHash{typ, maphash.Comparable(p.seed, key)}
	for _, ref := range p.slots[sum] {
		if v := ref.Value(); v != nil && p.key(v) == key {
			return v
		}
	}
	if p.remaining == 0 {
		p.sweep()
	}
	p.remaining--
	p.slots[sum] = append(p.slots[sum], weak.Make(ptr))
	return nil
}

// Charge sweeps to insertions, including repeated misses in the same bucket.
func (p *InternPool) sweep() {
	for k, refs := range p.slots {
		refs = slices.DeleteFunc(refs, func(w weak.Pointer[Slot]) bool { return w.Value() == nil })
		if len(refs) == 0 {
			delete(p.slots, k)
		} else {
			p.slots[k] = refs
		}
	}
	p.remaining = max(64, len(p.slots))
}
