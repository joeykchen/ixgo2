package engine

import (
	"go/token"
	"sync"
	"sync/atomic"

	"github.com/visualfc/gid"
)

type ExecutionPosition struct {
	Position              token.Position
	GoroutineID, Sequence uint64
	Clear                 bool
	Stack                 []token.Position
}

type ExecutionOptions struct {
	Filter         func(token.Position) bool
	ReportRepeated bool
	TrackStack     bool
}

// ExecutionTracker can be shared by independent programs and instances.
// Hooks run synchronously without the tracker lock.
type ExecutionTracker struct {
	options   ExecutionOptions
	notify    func(ExecutionPosition)
	closed    atomic.Bool
	mu        sync.Mutex
	next, seq uint64
	active    map[uint64]uint64
	running   map[uint64]*execution
}

func NewExecutionTracker(notify func(ExecutionPosition), options ...ExecutionOptions) *ExecutionTracker {
	if len(options) > 1 {
		panic("ixgo2: multiple execution options")
	}
	t := &ExecutionTracker{notify: notify, active: map[uint64]uint64{}, running: map[uint64]*execution{}}
	if len(options) == 1 {
		t.options = options[0]
	}
	if notify == nil {
		t.closed.Store(true)
	}
	return t
}

// CurrentID identifies the script task executing on the caller's goroutine.
// It returns zero outside a tracked call, during suspension or after Close.
func (t *ExecutionTracker) CurrentID() uint64 {
	if t == nil || t.closed.Load() {
		return 0
	}
	worker := gid.Get()
	t.mu.Lock()
	defer t.mu.Unlock()
	if e := t.running[worker]; e != nil {
		return e.id
	}
	return 0
}

// Close ends this session permanently. It can be called from a notification
// and does not wait for older callbacks to return.
func (t *ExecutionTracker) Close() {
	if t == nil || t.closed.Swap(true) {
		return
	}
	t.mu.Lock()
	var clears []ExecutionPosition
	for id := range t.active {
		t.seq++
		clears = append(clears, ExecutionPosition{GoroutineID: id, Sequence: t.seq, Clear: true})
	}
	t.active = nil
	t.mu.Unlock()
	for _, e := range clears {
		t.notify(e)
	}
}

func (t *ExecutionTracker) publish(event ExecutionPosition) {
	t.mu.Lock()
	if t.closed.Load() {
		t.mu.Unlock()
		return
	}
	t.seq++
	event.Sequence = t.seq
	t.active[event.GoroutineID] = event.Sequence
	t.mu.Unlock()
	if event.Clear {
		// Until delivery finishes Close may supersede this clear, and a
		// reentrant call may already have replaced it with a newer event.
		defer t.retire(event)
	}
	t.notify(event)
}

func (t *ExecutionTracker) retire(e ExecutionPosition) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.active[e.GoroutineID] == e.Sequence {
		delete(t.active, e.GoroutineID)
	}
}

// Only frames which passed the filter have a saved source position.
type sourceFrame struct {
	depth    int
	position token.Position
}

type execution struct {
	tracker *ExecutionTracker
	id      uint64
	frames  []sourceFrame
	outer   *execution
}

// A synchronous host call can enter another program sharing this tracker.
// Suspended invocations and script goroutines need independent positions.
func (t *ExecutionTracker) attach(f *Func) uint64 {
	worker := gid.Get()
	t.mu.Lock()
	parent := t.running[worker]
	if f.state.activity == nil {
		// Only the root running Call/Resume is a synchronous entry.
		// A spawned worker gets its own ID even inside a nested call.
		// Allocate before filtering so invisible tasks stay distinct.
		var id uint64
		if parent != nil && f.running.Load() {
			id = parent.id
		} else {
			t.next++
			id = t.next
		}
		f.state.activity = &execution{tracker: t, id: id}
	}
	f.state.activity.outer = parent
	t.running[worker] = f.state.activity
	t.mu.Unlock()
	return worker
}

func (t *ExecutionTracker) detach(worker uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.running[worker]
	if s.outer == nil {
		delete(t.running, worker)
	} else {
		t.running[worker] = s.outer
		s.outer = nil
	}
}

func sameLine(a, b token.Position) bool { return a.Filename == b.Filename && a.Line == b.Line }

func (s *execution) send() {
	e := ExecutionPosition{GoroutineID: s.id}
	for cur := s; cur != nil && cur.id == s.id; cur = cur.outer {
		frames := cur.frames
		if len(frames) == 0 {
			continue
		}
		if !e.Position.IsValid() {
			e.Position = frames[len(frames)-1].position
		}
		if !s.tracker.options.TrackStack {
			break
		}
		for j := len(frames) - 1; j >= 0; j-- {
			e.Stack = append(e.Stack, frames[j].position)
		}
	}
	e.Clear = !e.Position.IsValid()
	s.tracker.publish(e)
}

func (s *execution) line(depth int, p token.Position) {
	opt := s.tracker.options
	if !p.IsValid() || opt.Filter != nil && !opt.Filter(p) {
		return
	}
	n := len(s.frames)
	changed := n == 0 || !sameLine(s.frames[n-1].position, p)
	if n == 0 || s.frames[n-1].depth != depth {
		s.frames = append(s.frames, sourceFrame{depth, p})
		changed = changed || opt.TrackStack
	} else {
		s.frames[n-1].position = p
	}
	if changed || opt.ReportRepeated {
		s.send()
	}
}

// Returning restores the latest accepted caller column, even when
// several intervening frames had no source position. Each frame pops once.
func (f *Func) restorePosition(depth int) {
	s := f.state.activity
	if s == nil {
		return
	}
	if depth == 0 {
		f.state.activity = nil
	}
	n := len(s.frames)
	if n == 0 || s.frames[n-1].depth <= depth {
		return
	}
	prev := s.frames[n-1].position
	for n > 0 && s.frames[n-1].depth > depth {
		n--
	}
	s.frames = s.frames[:n]
	if n == 0 || s.tracker.options.TrackStack || !sameLine(prev, s.frames[n-1].position) {
		s.send()
	}
}

// Both function and instruction indices are limited to 16 bits. Reserve
// offset zero for the entry (declaration) and the lowest block for the VM.
const panicPC = 1

func (fn *Function) virtualPC() uintptr { return (uintptr(fn.ID) + 1) << 16 }

func (p *Program) lookupPC(pc uintptr, out []Slot) {
	clear(out[:5])
	if pc == panicPC {
		out[0].Text, out[1].Text, out[2].I, out[3].I, out[4].I = "runtime.gopanic", "runtime/panic.go", 1, panicPC, 1
		return
	}
	index := int(pc>>16) - 1
	if index < 0 || index >= len(p.code.Funcs) {
		return
	}
	fn := p.code.Funcs[index]
	offset := int(pc & 0xffff)
	if offset > len(fn.Locations) {
		return
	}
	pos := fn.Entry
	if offset != 0 {
		pos = fn.Locations[offset-1]
	}
	where := p.code.Files.Position(pos)
	out[0].Text, out[1].Text, out[2].I = fn.Qualified, where.Filename, where.Line
	out[3].I, out[4].I = int(fn.virtualPC()), p.code.Files.Position(fn.Entry).Line
	if fn.MethodWrap {
		out[1].Text, out[2].I, out[4].I = "<autogenerated>", 1, 1
	}
}

// A deferred handler may observe frames that have already been popped.
// Each nested panic shares the tail of the previous trace, even after recover.
type trace struct {
	pcs   []uintptr
	outer *trace
}

// Calls save the next PC. Deferred calls resume at the same drain instruction.
func (f *Frame) callPC(child *Frame) int {
	if child.deferred {
		return f.PC
	}
	return f.PC - 1
}

func (f *Func) walkFrames(pc int, visit func(*Frame, int) bool) {
	for j := len(f.state.Frames) - 1; j >= 0; j-- {
		fr := &f.state.Frames[j]
		if !visit(fr, pc) || j == 0 {
			return
		}
		pc = f.state.Frames[j-1].callPC(fr)
	}
}

func (f *Func) walkPCs(pc int, visit func(uintptr) bool) *trace {
	var history *trace
	f.walkFrames(pc, func(fr *Frame, pc int) bool {
		if !visit(fr.Fn.virtualPC() + uintptr(pc+1)) {
			return false
		}
		history = fr.history
		return history == nil
	})
	return history
}

func (f *Func) panicTrace(pc int) *trace {
	if !f.state.Instance.program.code.Tracing {
		return nil
	}
	t := &trace{pcs: []uintptr{panicPC}}
	t.outer = f.walkPCs(pc, func(addr uintptr) bool {
		t.pcs = append(t.pcs, addr)
		return true
	})
	return t
}

func (f *Func) capturePCs(pc, skip int, dst []uintptr) (n int) {
	if skip < 0 || len(dst) == 0 {
		return 0
	}
	write := func(addr uintptr) bool {
		if skip > 0 {
			skip--
			return true
		}
		dst[n] = addr
		n++
		return n < len(dst)
	}
	for t := f.walkPCs(pc, write); t != nil; t = t.outer {
		for _, addr := range t.pcs {
			if !write(addr) {
				return n
			}
		}
	}
	return n
}
