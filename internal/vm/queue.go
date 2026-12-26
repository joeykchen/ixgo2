package vm

import "slices"

const quantum = 64

// RunQueue schedules cooperative tasks. A host suspension preserves both
// the current task and the unspent portion of its quantum.
type RunQueue[T any] struct {
	tasks                     []T
	index, remaining, stalled int
	preempt                   bool
}

// Tasks is a read-only view in insertion order.
func (q *RunQueue[T]) Tasks() []T { return q.tasks }

func (q *RunQueue[T]) Len() int { return len(q.tasks) }

func (q *RunQueue[T]) Add(task T) {
	if len(q.tasks) == 0 {
		q.resetQuantum()
	}
	q.tasks = append(q.tasks, task)
}

// Yield expires the current quantum. Next handles rotation at a safe boundary.
func (q *RunQueue[T]) Yield() { q.remaining = 0 }

// Preempt gives the newest task a fresh slice at the next safe dispatch.
// The interrupted task still owns the slice being charged.
func (q *RunQueue[T]) Preempt() { q.preempt = true }

// Next switches tasks only outside atomic operations. Both a pending
// callback and an expired quantum wait one charged instruction at a time.
func (q *RunQueue[T]) Next(budget int, atomic func(T) bool) (T, int) {
	if q.preempt || q.remaining == 0 {
		switch {
		case atomic(q.tasks[q.index]):
			q.remaining = 1
		case q.preempt:
			q.preempt = false
			q.index = len(q.tasks) - 1
			q.remaining = quantum
		default:
			q.advance()
		}
	}
	return q.tasks[q.index], min(budget, q.remaining)
}

// Progress invalidates an incomplete pass of blocked tasks.
func (q *RunQueue[T]) Progress() { q.stalled = 0 }

// Charge reports whether every task has blocked without progress. The
// blocking instruction itself costs one unit, including on retries.
func (q *RunQueue[T]) Charge(used int, blocked bool) bool {
	if !blocked {
		q.stalled = 0
		q.remaining = max(0, q.remaining-used) // Yield may already have expired the slice.
		return false
	}
	if used > 1 {
		q.stalled = 0
	}
	q.stalled++
	q.advance()
	if q.stalled < len(q.tasks) {
		return false
	}
	q.stalled = 0
	return true
}

func (q *RunQueue[T]) resetQuantum() { q.remaining = quantum }

func (q *RunQueue[T]) advance() {
	q.index++
	if q.index == len(q.tasks) {
		q.index = 0
	}
	q.resetQuantum()
}

// Remove leaves the successor ready to run.
func (q *RunQueue[T]) Remove() T {
	task := q.tasks[q.index]
	q.tasks = slices.Delete(q.tasks, q.index, q.index+1)
	if q.index == len(q.tasks) {
		q.index = 0
	}
	q.resetQuantum()
	q.stalled = 0
	return task
}
