package engine

import (
	"maps"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"weak"

	"github.com/joeykchen/ixgo2/internal/engine/libcall"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
)

// Captured locals, new and addressed literals create heap objects. Globals, host
// pointers, interior addresses and stack locations cannot be registered.
type heapObject struct {
	cell    Slot
	queue   weak.Pointer[finalizerQueue]
	id      uint64
	exposed bool
	watched bool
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

	// Accessed only by the VM, never by a host GC callback.
	arrayIDs   map[storage.WeakTarget]*uint64
	arraySweep int
}

// A field's backing slice or element pointer need not point back to the
// record. Retain only exposed records with GC observers in this invocation,
// including across task switches, host reentry and budget suspension.
func (q *finalizerQueue) borrow(addr Slot, field Reg) {
	if q == nil {
		return
	}
	if obj := heapRoot(addr.X); obj != nil {
		// A direct array shares its GC target with every view. Elements
		// of a record array can instead expose separate allocations.
		if _, direct := obj.cell.X.(storage.OwnedArray); direct && addr.I == 0 && field == 0 {
			return
		}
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

func (q *finalizerQueue) watch(obj *heapObject) {
	if q != nil && obj != nil {
		obj.watched = true
		q.keep(obj)
	}
}

func (q *finalizerQueue) keep(obj *heapObject) {
	if obj.id == 0 && !obj.watched || !obj.exposed || q.active == nil {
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

func (t *DynamicType) acceptsFinalizerArg(id int) bool {
	if !t.hasView() || t.Kind != Callable {
		return false
	}
	s := t.Signature
	return s != nil && len(s.In) == 1 && s.In[0].ID == id
}

// Older images pass a statically checked closure. Boxed callbacks may
// return any number of values, but must still accept this exact pointer.
func (i *Instance) finalizerHandler(p *scriptBox, x any) *Closure {
	if p != nil {
		cb := i.checkedBox(x)
		if cb == nil || !cb.typ.acceptsFinalizerArg(p.typ.ID) {
			panic("runtime.SetFinalizer: invalid callback")
		}
		x = cb.value.X
		if x == nil {
			// Only a nil interface cancels. A typed nil faults on invocation
			// in the finalizer task, which can still be cancelled beforehand.
			fn := &Function{Module: i.program, Name: "runtime.SetFinalizer"}
			fn.Size, fn.Params = 2, []Kind{PointerKind}
			fn.Code = []Instruction{{Op: OpIndirect, A: 1}}
			fn.finishWrapper(0)
			return &Closure{Fn: fn}
		}
	}
	cl, _ := x.(*Closure)
	if cl == nil || cl.Fn == nil || len(cl.Fn.Params) != 1 || cl.Fn.Params[0] != PointerKind {
		panic("runtime.SetFinalizer: invalid callback")
	}
	return cl
}

func (obj *heapObject) ownsArray() bool {
	a, ok := obj.cell.X.(storage.OwnedArray)
	return ok && storage.OwnedBacking(a) != nil
}

// An array can outlive its wrapper. Share the registration ID by weak
// backing pointer and full extent without keeping the allocation alive.
func (q *finalizerQueue) arrayID(key storage.WeakTarget) *uint64 {
	if id := q.arrayIDs[key]; id != nil {
		return id
	}
	if q.arrayIDs == nil {
		q.arrayIDs = make(map[storage.WeakTarget]*uint64)
	}
	if len(q.arrayIDs) >= q.arraySweep {
		maps.DeleteFunc(q.arrayIDs, func(k storage.WeakTarget, _ *uint64) bool { return k.Resolve(false) == nil })
		q.arraySweep = max(64, 2*len(q.arrayIDs))
	}
	id := new(uint64)
	q.arrayIDs[key] = id
	return id
}

// A full slice view may have been restored before the owner registered
// a finalizer. Recheck the exact allocation when the view is used.
func (q *finalizerQueue) restoreArray(x any) any {
	p, ok := x.(*Slot)
	if !ok || p == nil || q == nil || len(q.arrayIDs) == 0 {
		return x
	}
	a, ok := p.X.(storage.ArrayView)
	if !ok || q.arrayIDs[weakenRoot(p)] == nil {
		return x
	}
	data := a.Elements()
	return &heapObject{cell: storage.View(storedArray(data).Own(data)), queue: q.handle, watched: true}
}

func (i *Instance) setFinalizer(ref, fn Slot) {
	p := i.checkedBox(ref.X)
	if p != nil {
		ref = p.value
	}
	q := i.finalizers
	obj, ok := q.restoreArray(ref.X).(*heapObject)
	if !ok || obj == nil || ref.I != 0 || q == nil || obj.queue != q.handle {
		panic("runtime.SetFinalizer: expected a standalone allocation in this instance")
	}
	id := &obj.id
	if obj.ownsArray() {
		id = q.arrayID(weakenRoot(obj))
	}
	if fn.X == nil {
		if *id != 0 {
			target, _ := obj.finalizerTarget(*id)
			runtime.SetFinalizer(target, nil)
			q.cancel(*id)
			*id = 0
		}
		return
	}
	if *id != 0 {
		panic("runtime.SetFinalizer: finalizer already set")
	}
	cl := i.finalizerHandler(p, fn.X)
	q.mu.Lock()
	defer q.mu.Unlock()
	q.next++
	target, callback := obj.finalizerTarget(q.next)
	*id = q.next
	q.handlers[q.next] = cl
	q.keep(obj)
	runtime.SetFinalizer(target, callback)
}

// A slice may outlive the VM pointer. Only owned arrays have a standalone
// allocation we can finalize and restore if the callback resurrects it.
func (obj *heapObject) finalizerTarget(id uint64) (any, any) {
	if a, ok := obj.cell.X.(storage.OwnedArray); ok {
		if storage.OwnedBacking(a) == nil {
			panic("runtime.SetFinalizer: zero-size array")
		}
		queue := obj.queue
		target, restore := a.FinalizerTarget()
		return target, func(ptr any) {
			postFinalizer(&heapObject{cell: storage.View(restore(ptr)), queue: queue, id: id})
		}
	}
	if _, ok := obj.cell.X.(storage.Cell); ok {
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

// Cleanups follow the same allocation through slicing and resurrection.
func addCleanup[T any](owner *T, x any, ticket cleanupTicket) runtime.Cleanup {
	if data := storage.OwnedBacking(x); data != nil {
		return storedArray(data).addCleanup(data, ticket)
	}
	return runtime.AddCleanup(owner, postCleanup, ticket)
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
		h.cleanup = addCleanup(obj, obj.X, h.ticket)
	case *heapObject:
		q.watch(obj)
		h.cleanup = addCleanup(obj, obj.cell.X, h.ticket)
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

type weakField[T fieldOwner | recordWrapper] struct {
	parent storage.WeakTarget
	index  int
}

func (p weakField[T]) Resolve(view bool) any {
	root := p.parent.Resolve(view)
	if !view || root == nil {
		return root
	}
	return T(fieldOwner{root, p.index})
}

func weakenRoot(x any) storage.WeakTarget {
	switch p := x.(type) {
	case fieldOwner:
		return weakField[fieldOwner]{weakenRoot(p.root), p.offset}
	case recordWrapper:
		return weakField[recordWrapper]{weakenRoot(p.root), p.offset}
	case *nativeRecord:
		return storage.Weaken[nativeRecord](p)
	case *heapObject, *Slot:
		// Like pointerKey, follow shared backing storage across aliases.
		switch a := resolvePointer(nil, p, 0).X.(type) {
		case storage.ArrayView:
			s := a.Elements()
			return storedArray(s).Weaken(s)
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
	return storedArrays[reflect.TypeOf(x).Elem().Kind()].Weaken(x)
}

var weakAdapters = map[string]libcall.Adapter{
	"weaken": libcall.Func[func(any) any](func(r []Slot, d, x, _ Reg) {
		p := r[x].X.(*scriptBox)
		q, root := p.owner.finalizers, weakenRoot(p.value.X)
		q.watch(heapRoot(p.value.X))
		if obj, ok := p.value.X.(*heapObject); ok && q != nil && obj.queue == q.handle && obj.ownsArray() {
			q.arrayID(root)
		}
		r[d] = Slot{X: weakBox{p.owner, p.typ, root, p.value.I}}
	}),
	"strengthen": libcall.Func[func(any) any](func(r []Slot, d, x, _ Reg) {
		p, ok := r[x].X.(weakBox)
		r[d] = Slot{}
		if !ok {
			return
		}
		if v := p.root.Resolve(true); v != nil {
			v = p.owner.finalizers.restoreArray(v)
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
