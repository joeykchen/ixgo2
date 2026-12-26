package engine

import (
	"cmp"
	"context"
	"runtime"
	"time"

	"github.com/joeykchen/ixgo2/internal/vm"
)

// ExecutionStats accumulates scheduler activity on one instance. SliceTime
// includes host calls and synchronous reentry. Nested durations may overlap.
// WaitTime covers context waits. CallbackYieldTime covers the scheduler hook.
type ExecutionStats struct {
	Slices, Units, BudgetStops             uint64
	Waits, CallbackYields                  uint64
	SliceTime, WaitTime, CallbackYieldTime time.Duration
	Exclusive                              ExecutionTimes
	pausedAt                               time.Time
	paused                                 time.Duration
}

// ExecutionTimes attributes each measured interval to its innermost phase.
type ExecutionTimes struct {
	Slice, Wait, CallbackYield time.Duration
}

// Total returns measured wall time without counting reentry twice.
func (t ExecutionTimes) Total() time.Duration { return t.Slice + t.Wait + t.CallbackYield }

// SetTimingPaused excludes parked intervals from Exclusive. The caller
// serializes transitions with the instance, including synchronous reentry.
// Repeating the current setting is a no-op. Counts, inclusive durations,
// instruction budgets and deadlines always use their ordinary semantics.
func (s *ExecutionStats) SetTimingPaused(paused bool) {
	if paused {
		if s.pausedAt.IsZero() {
			s.pausedAt = time.Now()
		}
	} else if !s.pausedAt.IsZero() {
		s.paused += time.Since(s.pausedAt)
		s.pausedAt = time.Time{}
	}
}

func (s *ExecutionStats) pausedTime(now time.Time) time.Duration {
	if !s.pausedAt.IsZero() {
		return s.paused + now.Sub(s.pausedAt)
	}
	return s.paused
}

// SetExecutionStats installs caller-owned counters. Pass nil to disable
// timing. Serialize access with execution, including reading the counters.
func (i *Instance) SetExecutionStats(stats *ExecutionStats) {
	i.stats = stats
}

type phaseStart struct {
	when    time.Time
	charged time.Duration
}

func (s *ExecutionStats) begin() phaseStart {
	now := time.Now()
	return phaseStart{now, s.Exclusive.Total() + s.pausedTime(now)}
}

// All nested phases have charged their own time by the time we return.
func (s *ExecutionStats) end(start phaseStart, inclusive, exclusive *time.Duration) {
	now := time.Now()
	elapsed := now.Sub(start.when)
	nested := s.Exclusive.Total() + s.pausedTime(now) - start.charged
	*inclusive += elapsed
	*exclusive += elapsed - nested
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
	if f.state.Instance.interrupt.Stopped() && (err == nil || isSuspension(err)) {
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

func isSuspension(err error) bool {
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
	if watch && (err == nil || isSuspension(err)) && !poll.Abort.Stopped() {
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
		var start phaseStart
		if stats != nil {
			start = stats.begin()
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
			stats.end(start, &stats.SliceTime, &stats.Exclusive.Slice)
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
	// Word frames cannot block on channels or own parked waiters.
	if f.state.Words != nil && f.state.Instance.elideReady {
		return f.executeWords(remaining, result, nil, poll)
	}
	f.unpark()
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
		if !keep && !isSuspension(err) {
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
		if (stepErr == nil || isSuspension(stepErr)) && poll.Stopped() {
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

func (c *taskCleanup) detach(f *Func) {
	f.unpark()
	for {
		for j := len(f.state.Frames) - 1; j >= 0; j-- {
			fr := &f.state.Frames[j]
			// Release library guards but do not run script defers.
			for d := fr.pending; d != nil; d = d.previous {
				d.guard.release()
			}
			if stop := f.takeCallbackStop(fr); stop != nil {
				c.stops = append(c.stops, stop)
			}
			if leave := f.takeLeave(fr); leave != nil {
				fn := fr.Fn
				c.notify = append(c.notify, func() { leave(fn.debugInfo(-1)) })
			}
		}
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
	f.state.group = nil
	clear(f.state.Regs)
	if f.state.Words != nil {
		f.state.Regs = nil
	}
}
