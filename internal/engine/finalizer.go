package engine

import (
	"hash/maphash"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"unsafe"
	"weak"

	"github.com/goplus/ixgo2/internal/engine/storage"
)

// Script new and addressed literals create standalone heap objects. Globals, host
// pointers, interior addresses and stack locations cannot be registered.
type heapObject struct {
	cell    Slot
	queue   weak.Pointer[finalizerQueue]
	id      uint64
	exposed bool
	cleanup bool
}

// Host GC callbacks never enter the interpreter or retain the instance.
// Registration, cancellation and GC notification share the same lock.
type finalizerQueue struct {
	active   *Func
	handle   weak.Pointer[finalizerQueue]
	handlers map[uint64]*Closure
	next     uint64
	mu       sync.Mutex
	ready    []gcCallback
	wake     chan struct{}
}

// A field's backing slice or element pointer need not point back to the
// record. Retain only exposed records with finalizers in this invocation,
// including across task switches, host reentry and budget suspension.
func (q *finalizerQueue) borrow(addr Slot, field Reg) {
	if q == nil || addr.I == 0 && field == 0 {
		return
	}
	if obj := heapRoot(addr.X); obj != nil {
		obj.exposed = true
		q.keep(obj)
	}
}

func pointerOwner(owner any) any {
	for {
		field, ok := owner.(fieldOwner)
		if !ok {
			return owner
		}
		owner = field.root
	}
}

func heapRoot(owner any) *heapObject {
	obj, _ := pointerOwner(owner).(*heapObject)
	return obj
}

func (q *finalizerQueue) keep(obj *heapObject) {
	if obj.id == 0 && !obj.cleanup || !obj.exposed || q.active == nil {
		return
	}
	if q.active.state.owners == nil {
		q.active.state.owners = make(map[*heapObject]struct{})
	}
	q.active.state.owners[obj] = struct{}{}
}

func newFinalizerQueue() *finalizerQueue {
	q := &finalizerQueue{handlers: make(map[uint64]*Closure), wake: make(chan struct{}, 1)}
	q.handle = weak.Make(q)
	return q
}

func (i *Instance) setFinalizer(ref, fn Slot) {
	obj, ok := ref.X.(*heapObject)
	q := i.finalizers
	if !ok || obj == nil || ref.I != 0 || q == nil || obj.queue != q.handle {
		panic("runtime.SetFinalizer: expected a standalone allocation in this instance")
	}
	if fn.X == nil {
		if obj.id != 0 {
			target, _ := obj.finalizerTarget(obj.id)
			runtime.SetFinalizer(target, nil)
			q.cancel(obj.id)
			obj.id = 0
		}
		return
	}
	if obj.id != 0 {
		panic("runtime.SetFinalizer: finalizer already set")
	}
	cl, ok := fn.X.(*Closure)
	if !ok || cl == nil || cl.Fn == nil || len(cl.Fn.Params) != 1 || cl.Fn.Params[0] != PointerKind || len(cl.Fn.Results) != 0 {
		panic("runtime.SetFinalizer: invalid callback")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.next++
	target, callback := obj.finalizerTarget(q.next)
	obj.id = q.next
	q.handlers[obj.id] = cl
	q.keep(obj)
	runtime.SetFinalizer(target, callback)
}

// A byte array can outlive its VM pointer through a slice. Attach the
// finalizer to the actual fresh backing allocation. The callback restores
// a VM address over those exact bytes, even if the script resurrects it.
func (obj *heapObject) finalizerTarget(id uint64) (any, any) {
	switch a := obj.cell.X.(type) {
	case storage.OwnedArray[byte]:
		n := len(a.Array)
		if n == 0 {
			panic("runtime.SetFinalizer: zero-length array")
		}
		typ := reflect.PointerTo(reflect.ArrayOf(n, reflect.TypeFor[byte]()))
		ptr := reflect.ValueOf([]byte(a.Array)).Convert(typ).Interface()
		queue := obj.queue
		return ptr, func(ptr any) {
			data := reflect.ValueOf(ptr).Elem().Bytes()
			postFinalizer(&heapObject{cell: storage.View(storage.OwnArray(data)), queue: queue, id: id})
		}
	case storage.Cell:
		panic("runtime.SetFinalizer: unsupported aliased storage")
	}
	return obj, postFinalizer
}

// No script pointer or callback can be retained by the host cleanup.
// An instance owns its script closures and schedules them on its VM.
type cleanupTicket struct {
	queue weak.Pointer[finalizerQueue]
	id    uint64
}

type cleanupHandle struct {
	ticket  cleanupTicket
	cleanup runtime.Cleanup
}

func postCleanup(ticket cleanupTicket) {
	if q := ticket.queue.Value(); q != nil {
		q.post(gcCallback{id: ticket.id})
	}
}

func registerCleanup(p *scriptBox, fn *Closure) *cleanupHandle {
	q := p.owner.finalizers
	if q == nil || fn == nil || fn.Fn == nil || len(fn.Fn.Params) != 0 || len(fn.Fn.Results) != 0 {
		panic("runtime.AddCleanup: invalid callback")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.next++
	h := &cleanupHandle{ticket: cleanupTicket{q.handle, q.next}}
	switch obj := pointerOwner(p.value.X).(type) {
	case *Slot:
		h.cleanup = runtime.AddCleanup(obj, postCleanup, h.ticket)
	case *heapObject:
		obj.cleanup = true
		q.keep(obj)
		if a, ok := obj.cell.X.(storage.OwnedArray[byte]); ok && len(a.Array) > 0 {
			h.cleanup = runtime.AddCleanup(&a.Array[0], postCleanup, h.ticket)
		} else {
			h.cleanup = runtime.AddCleanup(obj, postCleanup, h.ticket)
		}
	default:
		panic("runtime.AddCleanup: expected a script allocation")
	}
	q.handlers[h.ticket.id] = fn
	return h
}

type gcCallback struct {
	id  uint64
	obj *heapObject // nil for a cleanup, which has no access to the target.
}

func postFinalizer(obj *heapObject) {
	if q := obj.queue.Value(); q != nil {
		q.post(gcCallback{obj.id, obj})
	}
}

func (q *finalizerQueue) post(cb gcCallback) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.handlers[cb.id] == nil {
		return // Stop won the race with the host notification.
	}
	q.ready = append(q.ready, cb)
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *finalizerQueue) cancel(id uint64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.handlers, id)
	q.ready = slices.DeleteFunc(q.ready, func(cb gcCallback) bool { return cb.id == id })
	q.drainWake()
}

// A finalizer runs serially. Cleanups can communicate with one another
// and other script tasks. All callbacks use the caller's instruction budget.
func (q *finalizerQueue) schedule(f *Func) bool {
	if len(q.handlers) == 0 {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	ran := false
	waiting := q.ready[:0]
	for _, cb := range q.ready {
		cl := q.handlers[cb.id]
		if g := f.state.group; g != nil && (g.full(cl.Fn) || cb.obj != nil && g.finalizer != nil) {
			waiting = append(waiting, cb)
			continue
		}
		delete(q.handlers, cb.id)
		if cb.obj == nil {
			f.spawn(cl.Fn, cl, nil)
		} else {
			cb.obj.id = 0
			child := f.spawn(cl.Fn, cl, []Slot{{X: cb.obj}})
			f.state.group.finalizer = child
		}
		f.state.group.queue.Preempt()
		ran = true
	}
	clear(q.ready[len(waiting):])
	q.ready = waiting
	q.drainWake()
	return ran
}

func (q *finalizerQueue) drainWake() {
	if len(q.ready) == 0 {
		select {
		case <-q.wake:
		default:
		}
	}
}

var cleanupAdapters = map[string]LibraryAdapter{
	"registerCleanup": libraryFunc[func(any, func()) any](func(r []Slot, d, x, y Reg) {
		r[d] = Slot{X: registerCleanup(r[x].X.(*scriptBox), r[y].X.(*Closure))}
	}),
	"stopCleanup": libraryFunc[func(any)](func(r []Slot, _, x, _ Reg) {
		h := r[x].X.(*cleanupHandle)
		h.cleanup.Stop()
		if q := h.ticket.queue.Value(); q != nil {
			q.cancel(h.ticket.id)
		}
	}),
}

type weakTarget interface{ strong() any }

// Preserve the pointer's type and field path, without retaining its storage.
type weakBox struct {
	owner  *Instance
	typ    *DynamicType
	root   weakTarget
	offset int
}

type weakField struct {
	parent weakTarget
	index  int
}

func (p weakField) strong() any {
	if root := p.parent.strong(); root != nil {
		return fieldOwner{root, p.index}
	}
	return nil
}

// A slice-to-array conversion creates a temporary wrapper. Keep the weak
// reference to its original first element and the checked array extent.
// A negative extent denotes a direct pointer.
type weakCell[T any] struct {
	ptr    weak.Pointer[T]
	extent int
}

func weakenCell[T any](x any) weakTarget {
	if p, ok := x.(*T); ok {
		return weakCell[T]{weak.Make(p), -1}
	}
	a := x.([]T)
	return weakCell[T]{weak.Make(unsafe.SliceData(a)), len(a)}
}

func (p weakCell[T]) strong() any {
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
		return storage.NewView(storage.Records(r))
	}
	return storage.NewView(storage.Array[T](a))
}

func weakenRoot(x any) weakTarget {
	switch p := x.(type) {
	case fieldOwner:
		return weakField{weakenRoot(p.root), p.offset}
	case *heapObject, *Slot:
		// Like pointerKey, follow shared backing storage across aliases.
		switch a := resolvePointer(nil, p, 0).X.(type) {
		case storage.ArrayView:
			s := a.Elements()
			return storedArray(s).weaken(s)
		case storage.Addressable:
			return weakenRoot(a.Address())
		}
		if _, ok := p.(*Slot); ok {
			return weakenCell[Slot](p)
		}
		return weakenCell[heapObject](p)
	case projectedPointer:
		if p.array.Length == 0 {
			return weakenRoot(p.source.X)
		}
		return weakenRoot(p.cell().X)
	case *complex64:
		return weakenCell[complex64](p)
	case *complex128:
		return weakenCell[complex128](p)
	}
	return storedArrays[reflect.TypeOf(x).Elem().Kind()].weaken(x)
}

var weakAdapters = map[string]LibraryAdapter{
	"weaken": libraryFunc[func(any) any](func(r []Slot, d, x, _ Reg) {
		p := r[x].X.(*scriptBox)
		r[d] = Slot{X: weakBox{p.owner, p.typ, weakenRoot(p.value.X), p.value.I}}
	}),
	"strengthen": libraryFunc[func(any) any](func(r []Slot, d, x, _ Reg) {
		p, ok := r[x].X.(weakBox)
		r[d] = Slot{}
		if !ok {
			return
		}
		if v := p.root.strong(); v != nil {
			r[d].X = &scriptBox{p.owner, p.typ, Slot{X: v, I: p.offset}}
		}
	}),
}

type uniqueHash struct {
	typ  int
	hash uint64
}

// The per-instance index must not keep handles or their values alive.
// Hash the script map key, then resolve collisions using Go equality.
type uniquePool struct {
	seed      maphash.Seed
	slots     map[uniqueHash][]weak.Pointer[Slot]
	remaining int
}

func uniqueKey(c *Slot) any { return mapKey(int(AnyKind), c.X.(Fields)[0]) }

func (p *uniquePool) intern(c *scriptBox) any {
	ptr := c.value.X.(*Slot)
	key := uniqueKey(ptr)
	sum := uniqueHash{c.typ.ID, maphash.Comparable(p.seed, key)}
	for _, ref := range p.slots[sum] {
		if v := ref.Value(); v != nil && uniqueKey(v) == key {
			x := *c
			x.value.X = v
			return &x
		}
	}
	if p.remaining == 0 {
		p.sweep()
	}
	p.remaining--
	p.slots[sum] = append(p.slots[sum], weak.Make(ptr))
	return c
}

// Charge sweeps to insertions, including repeated misses in the same bucket.
func (p *uniquePool) sweep() {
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

var uniqueAdapters = map[string]LibraryAdapter{
	"newPool": libraryFunc[func() any](func(r []Slot, d, _, _ Reg) {
		r[d] = Slot{X: &uniquePool{seed: maphash.MakeSeed(), slots: make(map[uniqueHash][]weak.Pointer[Slot])}}
	}),
	"intern": libraryFunc[func(any, any) any](func(r []Slot, d, x, y Reg) {
		r[d] = Slot{X: r[x].X.(*uniquePool).intern(r[y].X.(*scriptBox))}
	}),
}
