package engine

import (
	"context"
	"fmt"
	"reflect"
)

type SelectArm struct {
	Instruction // same operands as an ordinary send or comma-ok receive
	PC          Reg
}

type Selection struct {
	Arms     []SelectArm
	Fallback Reg // zero means no default, since all targets follow opSelect
}

func selectState(in Instruction, r []Slot) (*Selection, []Slot) {
	if in.A == 0 {
		return r[in.D].X.(*Selection), r
	}
	s := r[0].X.(*dynamicSelect)
	return &s.Selection, s.operands
}

// Ordinary select arms carry a branch target. Dynamic arms carry the
// one-based case number, then return through the native query frame.
func selectTarget(in Instruction, r []Slot, chosen Reg, next int) int {
	if in.Op == OpSelect && in.A == DynamicSelectMode {
		r[0].X.(*dynamicSelect).finish(r, chosen)
		return next
	}
	return int(chosen)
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
	// Allow the cached arms plus context, interrupt and finalizer.
	// Count used cases since append may round capacity past that limit.
	if len(cases) <= MaxCachedChannelArms+3 {
		clear(cases)
		*b = cases[:0]
	}
}

func (s *Selection) SelectCases(f *Func, r []Slot) []reflect.SelectCase {
	instance := f.state.Instance
	cases := instance.selectBuf.take(len(s.Arms) + 1)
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
	setReceiveOK(r, a, true)
}

// A stalled group has already tried every script-to-script rendezvous.
// Wait on its external events and cancellation in one host select. No
// helper goroutine owns a VM stack or survives cancellation.
func Wait(f *Func, ctx context.Context) error {
	if stats := f.state.Instance.stats; stats != nil {
		stats.Waits++
		defer stats.end(stats.begin(), &stats.WaitTime, &stats.Exclusive.Wait)
	}
	tasks := f.tasks()
	instance := f.state.Instance
	cases := instance.selectBuf.take(2 + len(tasks))[:2]
	defer func() { instance.selectBuf.Put(cases) }()
	cases[0] = reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(ctx.Done())}
	cases[1] = reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(instance.interrupt.Done())}
	if q := instance.finalizers; q != nil {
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
