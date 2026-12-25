// Package sync implements cooperative synchronization for script tasks.
package sync

type WaitGroup struct {
	count int32
	ready chan bool
}

// Add changes a generation's counter and completion signal atomically.
func (wg *WaitGroup) Add(delta int) {
	old := wg.count
	wg.count += int32(delta)
	if wg.count < 0 {
		panic("sync: negative WaitGroup counter")
	}
	if old == 0 && wg.count > 0 {
		wg.ready = make(chan bool)
	} else if old > 0 && wg.count == 0 {
		close(wg.ready)
		wg.ready = nil
	}
}

func (wg *WaitGroup) Done() { wg.Add(-1) }

func (wg *WaitGroup) Wait() {
	if ready := wg.ready; ready != nil {
		<-ready
	}
}

func (wg *WaitGroup) Go(f func()) {
	wg.Add(1)
	go func() { defer wg.Done(); f() }()
}

// Once runs a function exactly once. Other callers must wait for the
// first call to finish, including its deferred calls.
type Once struct{ done chan bool }

// claim runs within one scheduler turn. The callback and the wait do not.
func (o *Once) claim() bool {
	if o.done != nil {
		return false
	}
	o.done = make(chan bool)
	return true
}

func (o *Once) Do(f func()) {
	if !o.claim() {
		<-o.done
		return
	}
	defer close(o.done)
	f()
}

// OnceFunc repeats a failed first call's panic for every caller.
func OnceFunc(f func()) func() {
	var once Once
	var completed bool
	var failure any
	return func() {
		once.Do(func() {
			defer func() {
				f = nil
				failure = recover()
				if failure != nil {
					panic(failure)
				}
			}()
			f()
			completed = true
		})
		if !completed {
			panic(failure)
		}
	}
}

func OnceValue[T any](f func() T) func() T {
	var value T
	call := OnceFunc(func() { value = f() })
	return func() T { call(); return value }
}

func OnceValues[A, B any](f func() (A, B)) func() (A, B) {
	var a A
	var b B
	call := OnceFunc(func() { a, b = f() })
	return func() (A, B) { call(); return a, b }
}

// Mutex uses a one-place script channel. Initialization must run in a single
// scheduler turn, but a waiter must yield to its owner.
type Mutex struct{ held chan bool }

func (m *Mutex) claim() chan bool {
	if m.held == nil {
		m.held = make(chan bool, 1)
	}
	return m.held
}

func (m *Mutex) Lock() { m.claim() <- true }
func (m *Mutex) TryLock() bool {
	select {
	case m.claim() <- true:
		return true
	default:
		return false
	}
}
func (m *Mutex) Unlock() {
	select {
	case <-m.held:
	default:
		panic("sync: unlock of unlocked mutex")
	}
}

// Locker represents an object that can be locked and unlocked.
type Locker interface {
	Lock()
	Unlock()
}

// A writer closes admission to new readers before waiting for the
// current readers. RUnlock never needs the admission lock.
type RWMutex struct {
	gate    Mutex
	readers WaitGroup
}

func (rw *RWMutex) RLock() {
	rw.gate.Lock()
	rw.admitReader()
}

func (rw *RWMutex) admitReader() {
	rw.readers.Add(1)
	rw.gate.Unlock()
}

func (rw *RWMutex) TryRLock() bool {
	if !rw.gate.TryLock() {
		return false
	}
	rw.admitReader()
	return true
}

func (rw *RWMutex) RUnlock() {
	if rw.readers.count <= 0 {
		panic("sync: RUnlock of unlocked RWMutex")
	}
	rw.readers.Done()
}

func (rw *RWMutex) Lock() {
	rw.gate.Lock()
	rw.readers.Wait()
}

func (rw *RWMutex) TryLock() bool {
	if !rw.gate.TryLock() {
		return false
	}
	if rw.readers.count != 0 {
		rw.gate.Unlock()
		return false
	}
	return true
}

func (rw *RWMutex) Unlock() { rw.gate.Unlock() }

type rlocker RWMutex

func (rw *RWMutex) RLocker() Locker { return (*rlocker)(rw) }
func (r *rlocker) Lock()            { (*RWMutex)(r).RLock() }
func (r *rlocker) Unlock()          { (*RWMutex)(r).RUnlock() }

// Map protects its table with a script lock. Never hold the lock while
// calling a visitor, which may itself change the table.
type Map struct {
	mu      Mutex
	entries map[any]any
}

func (m *Map) Load(key any) (any, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.entries[key]
	return v, ok
}
func (m *Map) Store(key, value any) { m.Swap(key, value) }
func (m *Map) put(key, value any) {
	if m.entries == nil {
		m.entries = make(map[any]any)
	}
	m.entries[key] = value
}
func (m *Map) Swap(key, value any) (any, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.entries[key]
	m.put(key, value)
	return old, ok
}
func (m *Map) LoadOrStore(key, value any) (any, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.entries[key]; ok {
		return old, true
	}
	m.put(key, value)
	return value, false
}
func (m *Map) Delete(key any) { m.LoadAndDelete(key) }
func (m *Map) LoadAndDelete(key any) (any, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.entries[key]
	delete(m.entries, key)
	return old, ok
}
func (m *Map) CompareAndSwap(key, old, new any) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v, ok := m.entries[key]; ok && v == old {
		m.entries[key] = new
		return true
	}
	return false
}
func (m *Map) CompareAndDelete(key, old any) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v, ok := m.entries[key]; ok && v == old {
		delete(m.entries, key)
		return true
	}
	return false
}
func (m *Map) Clear() { m.mu.Lock(); m.entries = nil; m.mu.Unlock() }

// Snapshot both parts under the lock. A key containing NaN cannot be looked up again.
type entry struct{ key, value any }

func (m *Map) snapshot() []entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	items := make([]entry, 0, len(m.entries))
	for k, v := range m.entries {
		items = append(items, entry{k, v})
	}
	return items
}
func (m *Map) Range(f func(any, any) bool) {
	for _, e := range m.snapshot() {
		if !f(e.key, e.value) {
			return
		}
	}
}

// Pool keeps at most one spare item per instance, avoiding unbounded
// retention in the absence of a per-script GC cycle.
type Pool struct {
	New   func() any
	mu    Mutex
	spare any
}

func (p *Pool) Put(x any) {
	if x != nil {
		p.mu.Lock()
		p.spare = x
		p.mu.Unlock()
	}
}

func (p *Pool) Get() any {
	p.mu.Lock()
	v := p.spare
	p.spare = nil
	p.mu.Unlock()
	if v == nil && p.New != nil {
		return p.New()
	}
	return v
}
