// Package trace tracks source positions of script tasks across calls and suspensions.
package trace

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
	running   map[uint64]*Activity
}

func New(notify func(ExecutionPosition), options ...ExecutionOptions) *ExecutionTracker {
	if len(options) > 1 {
		panic("ixgo2: multiple execution options")
	}
	if notify == nil {
		return &ExecutionTracker{}
	}
	t := &ExecutionTracker{notify: notify, active: map[uint64]uint64{}, running: map[uint64]*Activity{}}
	if len(options) == 1 {
		t.options = options[0]
	}
	return t
}

// Enabled reports whether the engine should record positions for t.
func Enabled(t *ExecutionTracker) bool { return t != nil && t.notify != nil && !t.closed.Load() }

// CurrentID identifies the script task executing on the caller's goroutine.
// It returns zero outside a tracked call, during suspension or after Close.
func (t *ExecutionTracker) CurrentID() uint64 {
	if !Enabled(t) {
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

// Activity holds one task's accepted source positions across suspensions.
type Activity struct {
	tracker *ExecutionTracker
	id      uint64
	frames  []sourceFrame
	outer   *Activity
}

// Attach resumes a task on this goroutine, creating its activity on first entry.
// A synchronous host call can enter another program sharing this tracker.
// Suspended invocations and script goroutines need independent positions.
func Attach(t *ExecutionTracker, s *Activity, synchronous bool) (*Activity, uint64) {
	worker := gid.Get()
	t.mu.Lock()
	parent := t.running[worker]
	if s == nil {
		// Only the root running Call/Resume is a synchronous entry.
		// A spawned worker gets its own ID even inside a nested call.
		// Allocate before filtering so invisible tasks stay distinct.
		var id uint64
		if parent != nil && synchronous {
			id = parent.id
		} else {
			t.next++
			id = t.next
		}
		s = &Activity{tracker: t, id: id}
	}
	s.outer = parent
	t.running[worker] = s
	t.mu.Unlock()
	return s, worker
}

// LinkHost makes a private iter.Pull goroutine see its caller's activity
// without changing that activity's own parent chain.
func (s *Activity) LinkHost() uint64 {
	if s == nil {
		return 0
	}
	worker := gid.Get()
	t := s.tracker
	t.mu.Lock()
	t.running[worker] = s
	t.mu.Unlock()
	return worker
}

func (s *Activity) UnlinkHost(worker uint64) {
	if s == nil {
		return
	}
	t := s.tracker
	t.mu.Lock()
	delete(t.running, worker)
	t.mu.Unlock()
}

// Detach restores the previous activity, if any.
func Detach(t *ExecutionTracker, worker uint64) {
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

func (s *Activity) send() {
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

// Line records an instruction at the given frame depth.
func (s *Activity) Line(depth int, p token.Position) {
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

// Restore returns to the latest accepted caller column, even when
// several intervening frames had no source position. Each frame pops once.
func (s *Activity) Restore(depth int) {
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
