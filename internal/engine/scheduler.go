package engine

import (
	"cmp"
	"context"
	"runtime"
	"time"

	"github.com/joeykchen/ixgo2/internal/vm"
)

// ExecutionStats accumulates scheduler activity on one instance. Nested
// calls charge time only to the innermost phase. SliceTime includes host
// work, WaitTime covers context waits and CallbackYieldTime covers hooks.
type ExecutionStats struct {
	Slices, Units, BudgetStops             uint64
	Waits, CallbackYields                  uint64
	SliceTime, WaitTime, CallbackYieldTime time.Duration
	pausedAt                               time.Time
	paused                                 time.Duration
}

// Total returns the sum of the three measured phase durations.
func (s *ExecutionStats) Total() time.Duration {
	return s.SliceTime + s.WaitTime + s.CallbackYieldTime
}

// SetTimingPaused excludes parked intervals from phase durations.
// Serialize transitions with execution. Repeated settings have no effect.
// Counts, budgets and deadlines continue while timing is paused.
func (s *ExecutionStats) SetTimingPaused(paused bool) {
	if s.pausedAt.IsZero() {
		if paused {
			s.pausedAt = time.Now()
		}
	} else if !paused {
		s.paused += time.Since(s.pausedAt)
		s.pausedAt = time.Time{}
	}
}

// SetExecutionStats installs caller-owned counters. Pass nil to disable
// timing. Serialize access with execution, including reading the counters.
func (i *Instance) SetExecutionStats(stats *ExecutionStats) {
	i.stats = stats
}

type phaseMark struct {
	when    time.Time
	charged time.Duration
}

func (s *ExecutionStats) mark() phaseMark {
	now := time.Now()
	charged := s.Total() + s.paused
	if !s.pausedAt.IsZero() {
		charged += now.Sub(s.pausedAt)
	}
	return phaseMark{now, charged}
}

// Nested phases charge their own active time. Subtract paused time once,
// even when the pause starts or ends in a nested phase.
func (s *ExecutionStats) end(start phaseMark, duration *time.Duration) {
	end := s.mark()
	*duration += end.when.Sub(start.when) - (end.charged - start.charged)
}

// Each Call or Resume supplies one instruction budget shared by all tasks.
// Only the root can publish a result. Pass its fresh destination through
// the scheduler so suspensions and worker-only resumes leave it empty.
func (f *Func) run(ctx context.Context, deadline *time.Time, result *Value) error {
	if q := f.state.Instance.finalizers; q != nil {
		outer := q.active
		q.active = f
		defer func() {
			q.active = outer
			if !f.suspended() {
				f.state.owners = nil
			}
		}()
	}
	returned := false
	defer func() {
		// A host can terminate its goroutine with runtime.Goexit. No
		// recoverable panic reaches the VM and no caller can resume it.
		if !returned {
			f.discard()
		}
	}()
	if PendingState(f) && !f.state.Instance.interrupt.Stopped() {
		f.resumeState()
	}
	err := f.runContext(ctx, deadline, f.Budget, result)
	returned = true
	if f.state.Instance.interrupt.Stopped() && (err == nil || IsSuspension(err)) {
		f.discard()
		*result = f.abortedResult()
		return nil
	}
	if err == ErrBudget {
		if stats := f.state.Instance.stats; stats != nil {
			stats.BudgetStops++
		}
		if PendingState(f) {
			f.suspendState()
		}
	}
	if s := f.state.Entry.Module.code.Exports; s != nil && err == nil {
		s.annotate(result, f.state.Entry)
	}
	return err
}

// IsSuspension reports whether a call needs a Resume or Cancel.
func IsSuspension(err error) bool {
	return err == ErrBudget || err == ErrYield || err == ErrWouldBlock
}

func (f *Func) abort(err error) error {
	f.discard()
	return err
}

// Dynamic results retain their arity. Typed Go adapters turn empty
// slots into the zero values of their declared result types.
func (f *Func) abortedResult() Value {
	switch n := len(f.state.Entry.Results); n {
	case 0:
		return Value{}
	case 1:
		return Any(nil)
	default:
		return Value{Slot{X: make([]Value, n)}, Tuple}
	}
}

func (f *Func) rootState() *funcState {
	if g := f.state.group; g != nil {
		return &g.root.state
	}
	return &f.state
}

func (f *Func) runContext(ctx context.Context, deadline *time.Time, left int, result *Value) error {
	poll := vm.Poll{Abort: &f.state.Instance.interrupt}
	// Keep ctx for Wait even when there is no cancellation to poll.
	// On Wasm, short slices let other Go goroutines run. JavaScript tasks
	// still need control to return to the event loop.
	watch := ctx != nil && ctx != context.Background() && ctx != context.TODO()
	if watch {
		poll.Watch(ctx)
	}
	quantum := 16384
	if watch || deadline != nil || runtime.GOOS == "js" && ctx != nil {
		quantum = 1024
	}
	err := f.runSlices(ctx, left, result, quantum, &poll, deadline)
	// A host can cancel on the last instruction of a budget or just
	// before a suspension. Never publish those results or continuations.
	if watch && (err == nil || IsSuspension(err)) && !poll.Abort.Stopped() {
		if cancel := poll.Err(); cancel != nil {
			*result = Value{}
			return f.abort(cancel)
		}
	}
	return err
}

// A blocked instruction already consumed one unit. Committing it on wakeup
// must neither charge it again nor start a fresh budget.
func (f *Func) runSlices(ctx context.Context, left int, result *Value, quantum int, poll *vm.Poll, deadline *time.Time) error {
	for left > 0 && !poll.Stopped() {
		limit := min(quantum, left)
		unused := limit
		stats := f.state.Instance.stats
		var start phaseMark
		if stats != nil {
			start = stats.mark()
		} else if deadline != nil {
			start.when = time.Now()
		}
		if deadline != nil && !start.when.Before(*deadline) {
			return ErrBudget
		}
		err := f.runSlice(&unused, result, poll)
		used := limit - unused
		left -= used
		if stats != nil {
			stats.Slices++
			stats.Units += uint64(used - poll.Discarded)
			stats.end(start, &stats.SliceTime)
		}
		switch err {
		case ErrBudget:
			if runtime.GOOS == "js" && left > 0 {
				runtime.Gosched()
			}
		case ErrWouldBlock:
			if ctx == nil {
				return err
			}
			if err = Wait(f, ctx); err != nil {
				return f.abort(err)
			}
		default:
			return err
		}
	}
	return ErrBudget
}

// A retry owns the channel operation until it blocks again, including
// while an observer reenters the instance from a different function.
func (f *Func) runTask(remaining *int, result *Value, poll *vm.Poll) error {
	if f.state.parked {
		if f.state.waiting != nil && f.state.Instance.elideReady && f.retryReceive(remaining) {
			return ErrWouldBlock
		}
		f.unpark()
	} else if f.state.Words != nil && f.state.Instance.elideReady {
		return f.executeWords(remaining, result, nil, poll)
	}
	err := f.dispatch(remaining, result, poll)
	if err == ErrWouldBlock {
		f.park()
	}
	return err
}

func (f *Func) scheduleFinalizers() {
	if q := f.state.Instance.finalizers; q != nil {
		q.schedule(f)
	}
}

// Run the root directly until it creates a task group.
func (f *Func) runSlice(remaining *int, result *Value, poll *vm.Poll) error {
	f.scheduleFinalizers()
	for f.state.group == nil {
		err := f.runTask(remaining, result, poll)
		if err != nil || len(f.state.Frames) == 0 || poll.Stopped() {
			return err
		}
	}
	return f.state.group.run(remaining, result, poll)
}

// A single-stack call needs no queue until it spawns its first worker.
type taskGroup struct {
	root            *Func
	nextID          uint64
	queue           vm.RunQueue[*Func]
	finalizer       *Func
	slots, maxTasks int
	workersOnly     bool
}

func (f *Func) tasks() []*Func {
	if f.state.group == nil {
		return []*Func{f}
	}
	return f.state.group.queue.Tasks()
}

// Visit tasks in creation order, including callers parked by iter.Pull.
func (f *Func) activeStacks(yield func(*callStack) bool) {
	for _, task := range f.tasks() {
		for stack := &task.state.callStack; stack != nil; stack = stack.Caller {
			if !yield(stack) {
				return
			}
		}
	}
}

// WorkersPending reports whether the root has returned and its workers
// are still suspended. A successful final Resume returns a zero Value.
func (f *Func) WorkersPending() bool {
	return f.state.group != nil && f.state.group.workersOnly
}

func (g *taskGroup) full(fn *Function) bool {
	return g.queue.Len() >= g.maxTasks || g.slots+fn.Size > MaxSlots
}

func (f *Func) spawn(fn *Function, env *Closure, args []Slot) *Func {
	if fn == nil {
		panic("go of nil func value")
	}
	if f.state.group == nil {
		f.state.group = &taskGroup{root: f, maxTasks: cmp.Or(f.state.Instance.config.MaxTasks, DefaultMaxTasks)}
		f.state.group.queue.Add(f)
	}
	g := f.state.group
	if g.full(fn) {
		panic("script goroutine limit exceeded")
	}
	child := &Func{PropagateHostPanics: f.PropagateHostPanics}
	g.nextID++
	child.state.taskID = g.nextID
	child.state.Instance, child.state.group = f.state.Instance, g
	child.state.frameLimit = int32(f.state.Instance.config.MaxCallFrames)
	child.state.epoch = f.state.epoch
	child.state.Entry, child.state.exitMode = fn, f.state.exitMode
	child.state.Regs = make([]Slot, fn.Size)
	copy(child.state.Regs, args)
	child.state.Push(fn, 0, 0)
	if env != nil {
		env.install(child.state.Regs, false)
	}
	g.queue.Add(child)
	g.slots += fn.Size
	return child
}

func (f *Func) inAtomic() bool {
	return len(f.state.Frames) > 0 && f.state.top().Fn.Atomic
}

func (g *taskGroup) run(remaining *int, result *Value, poll *vm.Poll) (err error) {
	root := g.root
	keep := false
	defer func() {
		if !keep && !IsSuspension(err) {
			root.discard()
		}
	}()
	for *remaining > 0 {
		task, limit := g.queue.Next(*remaining, (*Func).inAtomic)
		// A forced GC yields to peers before scanning their roots. Complete
		// the already charged instruction before its caller can continue.
		if top := task.state.top(); top.pendingGC {
			top.pendingGC = false
			if task.collect(poll) {
				continue
			}
			if poll.Stopped() {
				return ErrBudget
			}
		}
		var dst *Value
		rootTask := task == root
		if rootTask {
			dst = result
		}
		unused := limit
		// Only the group's return error determines whether it can resume.
		stepErr := task.runTask(&unused, dst, poll)
		used := limit - unused
		*remaining -= used
		if (stepErr == nil || IsSuspension(stepErr)) && poll.Stopped() {
			return ErrBudget
		}
		if g.queue.Charge(used, stepErr == ErrWouldBlock) {
			return ErrWouldBlock
		}
		switch stepErr {
		case nil, ErrGoexitDeadlock:
			if len(task.state.Frames) != 0 {
				break
			}
			if rootTask && stepErr == nil {
				keep = root.KeepWorkers && g.remove()
				g.workersOnly = keep
				return nil
			}
			if !g.remove() {
				if g.workersOnly {
					return nil
				}
				return ErrGoexitDeadlock
			}
		case ErrBudget, ErrWouldBlock:
		default:
			return stepErr
		}
	}
	return ErrBudget
}

func (g *taskGroup) remove() bool {
	root := g.root
	task := g.queue.Remove()
	if task != root {
		g.slots -= task.state.Entry.Size
	}
	if task == g.finalizer {
		g.finalizer = nil
	}
	// A finished worker may make room for more pending GC callbacks.
	root.scheduleFinalizers()
	return g.queue.Len() != 0
}

// Detach the whole group before calling any observer or parked host.
// Callbacks may reenter the instance, panic, or terminate their goroutine.
type taskCleanup struct {
	notify, stops []func()
}

func (f *Func) discard() {
	var c taskCleanup
	f.rootState().callbacks = 0
	// A worker can be inside a callback registered by its creator.
	tasks := f.tasks()
	for j := len(tasks) - 1; j >= 0; j-- {
		c.detach(tasks[j])
	}
	// The root can already have returned and left the runnable queue.
	f.state.group = nil
	f.state.owners = nil
	f.state.Cache.Reset()
	// Balance frame hooks before stopping hosts, innermost first.
	defer runCleanup(c.stops)
	runCleanup(c.notify)
}

func runCleanup(actions []func()) {
	for j := len(actions) - 1; j >= 0; j-- {
		defer actions[j]()
	}
}

// A local stop captures the private task cell. A running producer already
// belongs to the active chain. Only a dormant producer points to itself.
func (c *taskCleanup) iterator(f *Func, stop *Closure) {
	for _, cell := range stop.cells {
		co, _ := captureCell(cell).X.(*coroutine)
		if co != nil && co.stack.Caller == &co.stack {
			frames := co.stack.Frames
			co.stack = callStack{}
			c.frames(f, frames)
		}
	}
}

// Dormant hosts are already excluded from the active task's counters.
// Detach both kinds here, resetting the task counters once in detach.
func (c *taskCleanup) frames(f *Func, frames []Frame) {
	for j := len(frames) - 1; j >= 0; j-- {
		fr := &frames[j]
		if fr.deferred == iteratorStop {
			c.iterator(f, fr.env)
		}
		for d := fr.pending; d != nil; d = d.previous {
			d.guard.release()
			if d.kind == iteratorStop {
				c.iterator(f, d.env)
			}
		}
		if stop := fr.host.prepareStop(); stop != nil {
			fr.host = nil
			c.stops = append(c.stops, stop)
		}
		if leave := f.takeLeave(fr); leave != nil {
			fn := fr.Fn
			c.notify = append(c.notify, func() { leave(fn.debugInfo(-1)) })
		}
	}
}

func (c *taskCleanup) detach(f *Func) {
	f.unpark()
	for {
		c.frames(f, f.state.Frames)
		if f.state.Caller == nil {
			break
		}
		f.state.restoreCaller()
	}
	if a := f.state.activity; a != nil {
		f.state.activity = nil
		c.notify = append(c.notify, func() { a.Restore(0) })
	}
	clear(f.state.Frames)
	f.state.Frames = f.state.Frames[:0]
	f.state.deferredSlots, f.state.firstCached = 0, 0
	f.state.parkedHosts = 0
	f.state.group = nil
	clear(f.state.Regs)
	if f.state.Words != nil {
		f.state.Regs = nil
	}
}
