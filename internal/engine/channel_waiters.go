package engine

import (
	"math/rand/v2"
	"reflect"
	"weak"
)

// Large groups must not grow the idle node and select caches indefinitely.
const MaxCachedChannelArms = 2048

// Index by native identity, independent of the direction of the Go channel
// value. Keep only weak task references: a discarded handle may own the last
// reference to both the script stack and the channel.
type waitKey struct {
	channel uintptr
	send    bool
}

type channelWait struct {
	key        waitKey
	arm        int
	task       weak.Pointer[Func]
	prev, next *channelWait
	other      *channelWait // other arms of this task
}

type waitLine struct{ first, last *channelWait }

type channelWaiters struct {
	lines                  map[waitKey]waitLine
	free                   *channelWait
	count, sweepAt, cached int
}

// Unlike explicit cancellation, dropping a handle cannot unlink its
// nodes synchronously. Sweep at geometric growth boundaries.
func (q *channelWaiters) sweep() {
	for _, line := range q.lines {
		for item := line.first; item != nil; {
			next := item.next
			if item.task.Value() == nil {
				q.remove(item)
			}
			item = next
		}
	}
	q.sweepAt = max(16, 2*q.count)
}

func (q *channelWaiters) add(f *Func, key waitKey, arm int) {
	if q.count >= q.sweepAt {
		q.sweep()
	}
	w := q.free
	if w == nil {
		w = new(channelWait)
	} else {
		q.free = w.other
		q.cached--
	}
	line := q.lines[key]
	*w = channelWait{key: key, arm: arm, task: weak.Make(f), other: f.state.waiting}
	f.state.waiting = w
	line.pushBack(w)
	q.lines[key] = line
	q.count++
}

func (line *waitLine) pushBack(w *channelWait) {
	w.prev, w.next = line.last, nil
	if line.last == nil {
		line.first = w
	} else {
		line.last.next = w
	}
	line.last = w
}

func (line *waitLine) unlink(w *channelWait) {
	if w.prev == nil {
		line.first = w.next
	} else {
		w.prev.next = w.next
	}
	if w.next == nil {
		line.last = w.prev
	} else {
		w.next.prev = w.prev
	}
}

// A blocked retry rejoins the tail like a fresh registration, retaining
// its weak reference and leaving the queue and cache sizes unchanged.
func (q *channelWaiters) requeue(w *channelWait) {
	if w.next == nil {
		return
	}
	line := q.lines[w.key]
	line.unlink(w)
	line.pushBack(w)
	q.lines[w.key] = line
}

func (q *channelWaiters) remove(w *channelWait) {
	line := q.lines[w.key]
	line.unlink(w)
	if line.first == nil {
		delete(q.lines, w.key)
	} else {
		q.lines[w.key] = line
	}
	// Release references to the old queue before caching the node.
	if q.cached < MaxCachedChannelArms {
		*w = channelWait{other: q.free}
		q.free = w
		q.cached++
	}
	q.count--
}

func unbufferedID(ch any) uintptr {
	v := reflect.ValueOf(ch)
	if !v.IsValid() || v.Cap() != 0 {
		return 0
	}
	return v.Pointer()
}

func (f *Func) park() {
	f.state.parked = true
	var one [1]SelectArm
	_, r, arms := f.blocked(&one)
	for j, arm := range arms {
		if id := unbufferedID(r[arm.A].X); id != 0 {
			i := f.state.Instance
			if i.waiters == nil {
				i.waiters = &channelWaiters{lines: make(map[waitKey]waitLine)}
			}
			i.waiters.add(f, waitKey{id, arm.Op == OpChanSend}, j)
		}
	}
}

// A plain receive cannot match its own waiter. Retry in place unless a
// hook can reenter the instance. Sends can panic and need VM unwinding.
func (f *Func) retryReceive(remaining *int) (blocked bool) {
	top, r := f.currentFrame()
	in := top.Fn.Code[top.PC]
	if in.Op != OpChanRecv && in.Op != OpChanRecvOK {
		return false
	}
	*remaining--
	if f.exchange(r, in) {
		top.PC++
		return false
	}
	f.state.Instance.waiters.requeue(f.state.waiting)
	return true
}

func (f *Func) unpark() {
	f.state.parked = false
	w := f.state.waiting
	f.state.waiting = nil
	// RunInit discarded the previous generation wholesale.
	if f.state.epoch != f.state.Instance.epoch {
		return
	}
	for w != nil {
		next := w.other
		f.state.Instance.waiters.remove(w)
		w = next
	}
}

// All matching arms of the oldest waiter are adjacent, including aliases
// with different Go channel directions. Give them equal probability.
func (w *channelWait) chooseArm() int {
	n := 1
	chosen := w.arm
	for next := w.next; next != nil && next.task == w.task; next = next.next {
		n++
		if rand.IntN(n) == 0 {
			chosen = next.arm
		}
	}
	return chosen
}
