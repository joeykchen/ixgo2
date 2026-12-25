package engine

import (
	"reflect"
	"runtime"
	"slices"
	"sync"
	"weak"

	"github.com/joeykchen/ixgo2/internal/engine/libcall"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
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
	case storage.OwnedArray:
		data, ok := a.Elements().([]byte)
		if !ok {
			panic("runtime.SetFinalizer: unsupported aliased storage")
		}
		n := len(data)
		if n == 0 {
			panic("runtime.SetFinalizer: zero-length array")
		}
		typ := reflect.PointerTo(reflect.ArrayOf(n, reflect.TypeFor[byte]()))
		ptr := reflect.ValueOf(data).Convert(typ).Interface()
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
		a, _ := obj.cell.X.(storage.OwnedArray)
		data, _ := a.Elements().([]byte)
		if len(data) > 0 {
			h.cleanup = runtime.AddCleanup(&data[0], postCleanup, h.ticket)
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

var cleanupAdapters = map[string]libcall.Adapter{
	"registerCleanup": libcall.Func[func(any, func()) any](func(r []Slot, d, x, y Reg) {
		r[d] = Slot{X: registerCleanup(r[x].X.(*scriptBox), r[y].X.(*Closure))}
	}),
	"stopCleanup": libcall.Func[func(any)](func(r []Slot, _, x, _ Reg) {
		h := r[x].X.(*cleanupHandle)
		h.cleanup.Stop()
		if q := h.ticket.queue.Value(); q != nil {
			q.cancel(h.ticket.id)
		}
	}),
}

// Preserve the pointer's type and field path, without retaining its storage.
type weakBox struct {
	owner  *Instance
	typ    *DynamicType
	root   storage.WeakTarget
	offset int
}

type weakField struct {
	parent storage.WeakTarget
	index  int
}

func (p weakField) Strong() any {
	if root := p.parent.Strong(); root != nil {
		return fieldOwner{root, p.index}
	}
	return nil
}

func weakenRoot(x any) storage.WeakTarget {
	switch p := x.(type) {
	case fieldOwner:
		return weakField{weakenRoot(p.root), p.offset}
	case *nativeRecord:
		return storage.Weaken[nativeRecord](p)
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
			return storage.Weaken[Slot](p)
		}
		return storage.Weaken[heapObject](p)
	case projectedPointer:
		if p.array.Length == 0 {
			return weakenRoot(p.source.X)
		}
		return weakenRoot(p.cell().X)
	case *complex64:
		return storage.Weaken[complex64](p)
	case *complex128:
		return storage.Weaken[complex128](p)
	}
	return storedArrays[reflect.TypeOf(x).Elem().Kind()].weaken(x)
}

var weakAdapters = map[string]libcall.Adapter{
	"weaken": libcall.Func[func(any) any](func(r []Slot, d, x, _ Reg) {
		p := r[x].X.(*scriptBox)
		r[d] = Slot{X: weakBox{p.owner, p.typ, weakenRoot(p.value.X), p.value.I}}
	}),
	"strengthen": libcall.Func[func(any) any](func(r []Slot, d, x, _ Reg) {
		p, ok := r[x].X.(weakBox)
		r[d] = Slot{}
		if !ok {
			return
		}
		if v := p.root.Strong(); v != nil {
			r[d].X = &scriptBox{p.owner, p.typ, Slot{X: v, I: p.offset}}
		}
	}),
}

func internKey(p Slot) any { return hashKey(storage.Read(stableCell(p).X.(Fields)[0])) }

var uniqueAdapters = map[string]libcall.Adapter{
	"newPool": libcall.Func[func() any](func(r []Slot, d, _, _ Reg) {
		r[d] = Slot{X: storage.NewInternPool(internKey, weakenRoot)}
	}),
	"intern": libcall.Func[func(any, any) any](func(r []Slot, d, x, y Reg) {
		pool, c := r[x].X.(*storage.InternPool), r[y].X.(*scriptBox)
		ptr := pool.Intern(c.typ.ID, internKey(c.value), func() Slot { return c.value })
		if ptr.X != c.value.X {
			c = &scriptBox{c.owner, c.typ, ptr}
		}
		r[d] = Slot{X: c}
	}),
}
