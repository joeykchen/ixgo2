package storage

import (
	"hash/maphash"
	"slices"
	"unsafe"
	"weak"
)

// WeakTarget resolves to nil when the backing storage is gone. Resolve(true)
// restores the original pointer or view. Resolve(false) returns the backing
// pointer for a liveness check only, without rebuilding the view.
type WeakTarget interface{ Resolve(view bool) any }

// A slice-to-array conversion creates a temporary wrapper. Keep the weak
// reference to its original first element and the checked array extent.
// Direct pointers have no layout. Array identities always use the same
// canonical layout for a given backing type, including restored views.
type weakCell[T any] struct {
	ptr    weak.Pointer[T]
	extent int
	layout *ArrayLayout
}

func Weaken[T any](x any) WeakTarget {
	return weakCell[T]{ptr: weak.Make(x.(*T))}
}

func (l *ArrayLayout) Weaken(x any) WeakTarget { return l.weaken(l, x) }

func weaken[T any](l *ArrayLayout, x any) WeakTarget {
	if p, ok := x.(*T); ok {
		return weakCell[T]{ptr: weak.Make(p)}
	}
	a := x.([]T)
	return weakCell[T]{weak.Make(unsafe.SliceData(a)), len(a), l}
}

func (p weakCell[T]) Resolve(view bool) any {
	v := p.ptr.Value()
	if v == nil {
		return nil
	}
	if !view || p.layout == nil {
		return v
	}
	// v pins precisely the same backing allocation. Never expose spare capacity.
	return p.layout.view(p.layout.restore(v, p.extent))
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
	return Slot{X: s.root.Resolve(true), I: s.offset}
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

// Intern installs a cell only on a miss. A mutable owner may have been
// rebound since insertion. Check its current key before sharing the cell.
func (p *InternPool) Intern(typ int, key any, create func() Slot) Slot {
	sum := uniqueHash{typ, maphash.Comparable(p.seed, key)}
	for _, ref := range slices.Backward(p.slots[sum]) {
		if v, ok := liveSlot(ref); ok && p.key(v) == key {
			return v
		}
	}
	if p.remaining == 0 {
		p.sweep()
	} else if refs := p.slots[sum]; len(refs) != 0 {
		// Rebinding the same wrapper must not reactivate stale entries.
		p.prune(sum, refs)
	}
	p.remaining--
	ptr := create()
	p.slots[sum] = append(p.slots[sum], weakSlot{p.weaken(ptr.X), ptr.I})
	return ptr
}

// Charge sweeps to insertions. Whole-record assignment can replace a
// live wrapper's native pointer without calling its binding.
func (p *InternPool) sweep() {
	for k, refs := range p.slots {
		p.prune(k, refs)
	}
	p.remaining = max(64, len(p.slots))
}

func (p *InternPool) prune(k uniqueHash, refs []weakSlot) {
	refs = slices.DeleteFunc(refs, func(w weakSlot) bool {
		v, ok := liveSlot(w)
		return !ok || maphash.Comparable(p.seed, p.key(v)) != k.hash
	})
	if len(refs) == 0 {
		delete(p.slots, k)
	} else {
		p.slots[k] = refs
	}
}

func liveSlot(ref weakSlot) (Slot, bool) {
	v := ref.value()
	return v, v.X != nil
}
