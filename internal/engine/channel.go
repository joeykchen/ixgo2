package engine

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"time"
	"weak"

	"github.com/joeykchen/ixgo2/internal/engine/libcall"
)

// ErrWouldBlock suspends a call before an unavailable channel operation.
// Another call on this instance can complete the transfer. Resume continues
// after it or retries with the original operands. Cancel discards the call.
var ErrWouldBlock = errors.New("ixgo2: channel operation would block")

// Keep three consecutive directions for each representation. The Go type
// checker and interface descriptors retain the exact element type.
const channelBase Kind = 64

// Keep the original wire order even though reflect numbers the two
// directional channels in the opposite order.
var ChannelDirs = [...]reflect.ChanDir{reflect.BothDir, reflect.SendDir, reflect.RecvDir}

var channelElements = [...]Kind{Integer, Floating, Boolean, Text, ReferenceKind, AnyKind}

// Chan shares a native channel with the script. Like a bidirectional
// script channel it can also be passed to send-only and receive-only parameters.
func Chan[C chan int | chan float64 | chan bool | chan string | chan any](ch C) Value {
	var elem Kind
	switch any(ch).(type) {
	case chan int:
		elem = Integer
	case chan float64:
		elem = Floating
	case chan bool:
		elem = Boolean
	case chan string:
		elem = Text
	case chan any:
		elem = AnyKind
	}
	v := Value{k: ChannelType(elem, reflect.BothDir)}
	if ch != nil {
		v.slot.X = ch
	}
	return v
}

func ChannelType(elem Kind, dir reflect.ChanDir) Kind {
	for i, k := range channelElements {
		if k == elem {
			return channelBase + Kind(i)*3 + Kind(slices.Index(ChannelDirs[:], dir))
		}
	}
	return Void
}

func (k Kind) IsChannel() bool {
	return k >= channelBase && k < channelBase+3*Kind(len(channelElements))
}

func (k Kind) ChannelElem() Kind { return channelElements[(k-channelBase)/3] }

func (k Kind) channelDir() reflect.ChanDir {
	return ChannelDirs[(k-channelBase)%3]
}

func (k Kind) ScriptChannel() bool { return k.IsChannel() && k.ChannelElem() == ReferenceKind }

func (k Kind) accepts(src Kind) bool {
	return k == src || k.IsChannel() && src == k-(k-channelBase)%3
}

func (v Value) channelValue() any {
	switch v.k.ChannelElem() {
	case Integer:
		return channelHandle[int](v)
	case Floating:
		return channelHandle[float64](v)
	case Boolean:
		return channelHandle[bool](v)
	case Text:
		return channelHandle[string](v)
	case AnyKind:
		return channelHandle[any](v)
	}
	panic("script-only channel")
}

// Values obtained from an interface assertion can be directional already.
func channelSides[T any](x any) (chan<- T, <-chan T) {
	switch ch := x.(type) {
	case chan T:
		return ch, ch
	case chan<- T:
		return ch, nil
	case <-chan T:
		return nil, ch
	}
	return nil, nil
}

// Interface equality also compares dynamic direction. Channel equality
// compares just the underlying channel, even when the directions differ.
func sameChannel(a, b any) bool {
	return a == b || a != nil && b != nil && reflect.ValueOf(a).Pointer() == reflect.ValueOf(b).Pointer()
}

func channelHandle[T any](v Value) any {
	send, recv := channelSides[T](v.slot.X)
	switch v.k.channelDir() {
	case reflect.SendDir:
		return send
	case reflect.RecvDir:
		return recv
	}
	ch, _ := v.slot.X.(chan T)
	return ch
}

// D names the payload, A the channel (capacity for make), B the element
// kind. A failed send or receive leaves all registers unchanged.
func channelStep(r []Slot, in Instruction) bool {
	switch Kind(in.B) {
	case Integer:
		return channelOp(r, in, &r[in.D].I)
	case Floating:
		return channelOp(r, in, &r[in.D].F)
	case Boolean:
		return channelOp(r, in, &r[in.D].B)
	case Text:
		return channelOp(r, in, &r[in.D].Text)
	case AnyKind:
		return channelOp(r, in, &r[in.D].X)
	case ReferenceKind:
		if in.Op == OpChanRecv || in.Op == OpChanRecvOK {
			switch ch := r[in.A].X.(type) {
			case <-chan time.Time, <-chan struct{}:
				v, ok := reflect.ValueOf(ch).TryRecv()
				if !v.IsValid() {
					return false
				}
				assignReceive(r, in, v, ok)
				return true
			}
		}
		// Preserve the full slot for script-only values.
		return channelOp(r, in, &r[in.D])
	}
	panic("invalid channel element")
}

// A timer carries a native time.Time until a receive commits. Ordinary
// script-only channels carry private slots and require no conversion.
func assignReceive(r []Slot, in Instruction, value reflect.Value, ok bool) {
	x := value.Interface()
	if Kind(in.B) == ReferenceKind {
		switch v := x.(type) {
		case struct{}:
			r[in.D] = Slot{X: Fields{}}
		case time.Time:
			r[in.D] = libcall.TimeSlot(v)
		case Slot:
			r[in.D] = v
		default:
			panic("unsupported native signal channel")
		}
	} else {
		r[in.D], _ = assertValue(x, Kind(in.B))
	}
	if in.Op == OpChanRecvOK {
		r[in.D+1].B = ok
	}
}

type channelSizeError struct{}

func (channelSizeError) Error() string { return "makechan: size out of range" }
func (channelSizeError) RuntimeError() {}

func channelOp[T any](r []Slot, in Instruction, payload *T) bool {
	if in.Op == OpChanMake {
		n := r[in.A].I
		if n > MaxElements {
			// A private slot may represent a zero-size script element.
			if Kind(in.B) != ReferenceKind && uint64(n) > maxMakeLen[T]() {
				panic(channelSizeError{})
			}
			panic("channel capacity exceeds limit")
		}
		r[in.D] = Slot{X: make(chan T, n)}
		return true
	}
	send, recv := channelSides[T](r[in.A].X)
	switch in.Op {
	case OpChanSend:
		select {
		case send <- *payload:
		default:
			return false
		}
	case OpChanRecv, OpChanRecvOK:
		select {
		case v, ok := <-recv:
			*payload = v
			if in.Op == OpChanRecvOK {
				r[in.D+1].B = ok
			}
		default:
			return false
		}
	case OpChanClose:
		close(send)
	case OpChanLen:
		if recv != nil {
			r[in.D].I = len(recv)
		} else {
			r[in.D].I = len(send)
		}
	case OpChanCap:
		if recv != nil {
			r[in.D].I = cap(recv)
		} else {
			r[in.D].I = cap(send)
		}
	}
	return true
}

type SelectArm struct {
	Instruction // same operands as an ordinary send or comma-ok receive
	PC          Reg
}

type Selection struct {
	Arms     []SelectArm
	Fallback Reg // zero means no default, since all targets follow opSelect
}

// A single communication needs no reflection. For multiple arms let Go
// choose atomically among ready cases. An extra default keeps the VM
// resumable when no arm can proceed, including select{} and nil channels.
func (s *Selection) Choose(f *Func, r []Slot) Reg {
	switch len(s.Arms) {
	case 0:
		return s.Fallback
	case 1:
		arm := s.Arms[0]
		if f.exchange(r, arm.Instruction) {
			return arm.PC
		}
		return s.Fallback
	}
	cases := s.SelectCases(f, r)
	defer f.state.Instance.selectBuf.Put(cases)
	chosen, value, ok := reflect.Select(cases)
	if chosen == len(s.Arms) {
		return s.Fallback
	}
	arm := s.Arms[chosen]
	if cases[chosen].Chan == PeerReady {
		// The real channel may have closed while this peer was suspended.
		if !f.exchange(r, arm.Instruction) {
			return s.Fallback
		}
	} else if arm.Op == OpChanRecvOK {
		assignReceive(r, arm.Instruction, value, ok)
	}
	return arm.PC
}

// A closed, private channel gives a waiting script peer the same chance
// as every other ready case in the native select. Probing has no effects.
var PeerReady = func() reflect.Value {
	c := make(chan struct{})
	close(c)
	return reflect.ValueOf(c)
}()

// The scheduler borrows one scratch slice at a time. Detaching it also
// keeps a nested invocation through a host context from overwriting it.
type selectBuffer []reflect.SelectCase

func SelectBufOf(i *Instance) *selectBuffer { return &i.selectBuf }

func (b *selectBuffer) take(n int) []reflect.SelectCase {
	buf := *b
	*b = nil
	if cap(buf) < n {
		return make([]reflect.SelectCase, n)
	}
	return buf[:n]
}

func (b *selectBuffer) Put(cases []reflect.SelectCase) {
	// Allow two arms per task plus context, interrupt and finalizer.
	// Count used cases since append may round capacity past that limit.
	if len(cases) <= 2*MaxTasks+3 {
		clear(cases)
		*b = cases[:0]
	}
}

func (s *Selection) SelectCases(f *Func, r []Slot) []reflect.SelectCase {
	cases := f.state.Instance.selectBuf.take(len(s.Arms) + 1)
	for i, arm := range s.Arms {
		if f.rendezvous(r, arm.Instruction, false) {
			cases[i] = reflect.SelectCase{Dir: reflect.SelectRecv, Chan: PeerReady}
		} else {
			cases[i] = arm.nativeCase(r)
		}
	}
	cases[len(s.Arms)].Dir = reflect.SelectDefault
	return cases
}

func (arm SelectArm) nativeCase(r []Slot) reflect.SelectCase {
	c := reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(r[arm.A].X)}
	if arm.Op == OpChanSend && c.Chan.IsValid() {
		c.Dir = reflect.SelectSend
		switch Kind(arm.B) {
		case ReferenceKind:
			c.Send = reflect.ValueOf(r[arm.D])
		case AnyKind:
			// A nil interface still needs a valid, typed reflect.Value.
			c.Send = reflect.ValueOf(&r[arm.D].X).Elem()
		default:
			c.Send = reflect.ValueOf(Value{r[arm.D], Kind(arm.B)}.Interface())
		}
	}
	return c
}

func (f *Func) currentFrame() (*Frame, []Slot) {
	top := &f.state.Frames[len(f.state.Frames)-1]
	return top, f.state.Regs[top.Base:]
}

func (f *Func) blocked(one *[1]SelectArm) (*Frame, []Slot, []SelectArm) {
	top, r := f.currentFrame()
	op := top.Fn.Code[top.PC]
	if op.Op == OpSelect {
		plan, operands := selectState(op, r)
		return top, operands, plan.Arms
	}
	one[0] = SelectArm{Instruction: op, PC: Reg(top.PC + 1)}
	return top, r, one[:]
}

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

func (q *channelWaiters) add(f *Func, key waitKey, arm int) {
	if q.count >= q.sweepAt {
		// Unlike explicit cancellation, dropping a handle cannot unlink
		// its nodes synchronously. Sweep at geometric growth boundaries.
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
	w := q.free
	if w == nil {
		w = new(channelWait)
	} else {
		q.free = w.other
		q.cached--
	}
	line := q.lines[key]
	*w = channelWait{key: key, arm: arm, task: weak.Make(f), other: f.state.waiting, prev: line.last}
	f.state.waiting = w
	if line.last == nil {
		line.first = w
	} else {
		line.last.next = w
	}
	line.last = w
	q.lines[w.key] = line
	q.count++
}

func (q *channelWaiters) remove(w *channelWait) {
	line := q.lines[w.key]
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
	if line.first == nil {
		delete(q.lines, w.key)
	} else {
		q.lines[w.key] = line
	}
	// Reuse up to two arms per task, with no references to the old queues.
	if q.cached < 2*MaxTasks {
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
	var one [1]SelectArm
	_, r, arms := f.blocked(&one)
	for j, arm := range arms {
		if id := unbufferedID(r[arm.A].X); id != 0 {
			i := f.state.Instance
			if i.waiters == nil {
				i.waiters = &channelWaiters{lines: make(map[waitKey]waitLine), sweepAt: 16}
			}
			i.waiters.add(f, waitKey{id, arm.Op == OpChanSend}, j)
		}
	}
}

func (f *Func) unpark() {
	w := f.state.waiting
	f.state.waiting = nil
	if f.state.epoch == f.state.Instance.epoch {
		for w != nil {
			next := w.other
			f.state.Instance.waiters.remove(w)
			w = next
		}
	}
}

// Native nonblocking operations cannot meet another suspended script on
// an unbuffered channel. Commit both sides together, including select PCs.
func (f *Func) exchange(r []Slot, in Instruction) bool {
	return channelStep(r, in) || f.rendezvous(r, in, true)
}

// A select probes every channel before committing to the chosen arm.
// No peer can advance between the probe and commit in this instance.
func (f *Func) rendezvous(r []Slot, in Instruction, commit bool) bool {
	ch := r[in.A].X
	q := f.state.Instance.waiters
	if q == nil || q.count == 0 {
		return false
	}
	key := waitKey{unbufferedID(ch), in.Op != OpChanSend}
	for w := q.lines[key].first; w != nil; w = q.lines[key].first {
		peer := w.task.Value()
		if peer == nil {
			q.remove(w)
			continue
		}
		if commit {
			var one [1]SelectArm
			top, other, arms := peer.blocked(&one)
			arm := arms[w.chooseArm()]
			transfer(r, in, other, arm.Instruction)
			peer.finishChannel(top, arm)
		}
		return true
	}
	return false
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

func (f *Func) finishChannel(top *Frame, arm SelectArm) {
	top.PC = selectTarget(top.Fn.Code[top.PC], f.state.Regs[top.Base:], arm.PC, top.PC+1)
	f.unpark()
	if f.state.group != nil {
		f.state.group.queue.Progress()
	}
}

func transfer(r []Slot, a Instruction, other []Slot, b Instruction) {
	if a.Op == OpChanSend {
		a, b = b, a
		r, other = other, r
	}
	r[a.D] = other[b.D]
	if a.Op == OpChanRecvOK {
		r[a.D+1].B = true
	}
}

// A stalled group has already tried every script-to-script rendezvous.
// Wait on its external events and cancellation in one host select. No
// helper goroutine owns a VM stack or survives cancellation.
func Wait(f *Func, ctx context.Context) error {
	tasks := f.tasks()
	cases := f.state.Instance.selectBuf.take(2 + len(tasks))[:2]
	defer func() { f.state.Instance.selectBuf.Put(cases) }()
	cases[0] = reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(ctx.Done())}
	cases[1] = reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(f.state.Instance.interrupt.Done())}
	if q := f.state.Instance.finalizers; q != nil {
		cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(q.wake)})
	}
	firstTask := len(cases)
	var one [1]SelectArm
	for _, task := range tasks {
		_, r, arms := task.blocked(&one)
		if len(cases)+len(arms) > 65536 {
			return fmt.Errorf("too many channel cases")
		}
		for _, arm := range arms {
			cases = append(cases, arm.nativeCase(r))
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	n, value, ok := waitCase(cases)
	if n == 0 {
		return ctx.Err()
	}
	if n < firstTask {
		return nil // Retry a closed send, abort or process pending finalizers.
	}
	// No task runs while the host is blocked, so decode the chosen index
	// in the same order without building a parallel list of task pointers.
	n -= firstTask
	for _, task := range tasks {
		top, r, arms := task.blocked(&one)
		if n >= len(arms) {
			n -= len(arms)
			continue
		}
		arm := arms[n]
		if arm.Op != OpChanSend {
			assignReceive(r, arm.Instruction, value, ok)
		}
		task.finishChannel(top, arm)
		return nil
	}
	panic("invalid channel selection")
}

// A host can close a channel while its sender is asleep. Retry in the VM
// so the panic is attributed to the script PC and can be recovered there.
func waitCase(cases []reflect.SelectCase) (index int, value reflect.Value, ok bool) {
	defer func() {
		if v := recover(); v != nil {
			if fmt.Sprint(v) != "send on closed channel" {
				panic(v)
			}
			index = -1
		}
	}()
	return reflect.Select(cases)
}
