package engine

import (
	"cmp"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine/trace"
	"github.com/joeykchen/ixgo2/internal/vm"
)

type Frame struct {
	Fn          *Function
	env         *Closure
	cachedFn    *Function
	cachedEnv   *Closure
	cachedFn2   *Function
	cachedEnv2  *Closure
	PC, Base    int
	nextBase    uint32 // register window offsets are bounded by MaxSlots
	cached2Base uint32
	dst         Reg
	MemoPeak    uint16 // largest memoized child stack, in memoBlock units
	deferred    deferKind
	observed    bool
	exiting     bool
	pendingGC   bool
	host        *callbackSession
	pending     *deferred
	fault       *scriptPanic
	history     *trace.History
}

func (fr *Frame) childBase() int {
	if fr.nextBase != 0 {
		return int(fr.nextBase)
	}
	return fr.Base + fr.Fn.Size
}

// Reacquire the top frame after a push, pop or stack switch.
func (s *callStack) top() *Frame {
	return &s.Frames[len(s.Frames)-1]
}

// pop returns the parent on this stack. Keep the departed frame intact
// until the caller has consumed its result destination and observer state.
func (s *callStack) pop() *Frame {
	s.Frames = s.Frames[:len(s.Frames)-1]
	if len(s.Frames) == 0 {
		return nil
	}
	return s.top()
}

func (f *Func) currentFrame() (*Frame, []Slot) {
	top := f.state.top()
	return top, f.state.Regs[top.Base:]
}

// DropAfterCall distinguishes last-use clears from source assignments.
const DropAfterCall = 1

// A reused window can have a cached sibling between it and its next child.
func (s *callStack) pushFrame(fn *Function, env *Closure, base, next int, dst Reg) {
	s.Frames = append(s.Frames, Frame{Fn: fn, env: env, Base: base, nextBase: uint32(next), dst: dst})
}

func (f *callStack) Push(fn *Function, base int, dst Reg) {
	if base != 0 && fn.Module.code.Finalizers {
		// The callee has its own copy. Release dead caller arguments
		// before a GC in the callee can observe those duplicates.
		caller := f.top()
		for _, in := range caller.Fn.Code[caller.PC:] {
			if in.Op != vm.Zero || in.A != DropAfterCall {
				break
			}
			f.Regs[caller.Base+int(in.D)] = Slot{}
		}
	}
	end := base + fn.Size
	f.pushFrame(fn, nil, base, end, dst)
	if len(fn.Literals) == 0 {
		return
	}
	regs := f.Regs[base:end]
	literals := fn.Literals
	if init := fn.initLits; init != nil {
		for _, l := range init.ints {
			r := &regs[l.index]
			r.Kind = vm.IntKind
			r.I = l.val
		}
		literals = init.other
	}
	for j := range literals {
		l := &literals[j]
		regs[l.Index] = l.Val
	}
}

func (s *callStack) framesLeft() int {
	return cmp.Or(int(s.frameLimit), DefaultMaxCallFrames) - len(s.Frames)
}

func (s *callStack) checkStack(end int) {
	if s.framesLeft() <= 0 || end > MaxSlots {
		panic("script stack limit exceeded")
	}
}

func (f *Func) enter(callee *Function, env *Closure, args []Slot, dst Reg, pc int) {
	if callee == nil {
		panic(nilPointerError{})
	}
	top := f.state.top()
	base := top.childBase()
	end := base + callee.Size
	f.state.checkStack(end)
	if end > len(f.state.Regs) {
		f.state.Regs = slices.Grow(f.state.Regs, end-len(f.state.Regs))[:end]
	}
	if len(args) != 0 {
		vm.CopyRegisters(f.state.Regs[base:], args)
	}
	top.PC = pc
	f.state.Push(callee, base, dst)
	if env != nil {
		f.state.top().env = env
		env.install(f.state.Regs[base:], false)
	}
}

// An iterator may retain yield or recover a panic raised by its body. Track
// each invocation separately. Stack indices survive slice growth; the cell
// identity distinguishes a cancelled invocation from a later stack reuse.
type rangeState struct {
	caller, index int
	owner         *rangeState
	active, done  bool
	exit          Reg
}

func loopState(s Slot) *rangeState { return s.X.(*Slot).X.(*rangeState) }

// A yield may be called by a child task. Identify the live source frame
// by its unique state cell, without retaining a task after the loop exits.
func (s *rangeState) source(f *Func) (*callStack, *Frame) {
	for c := range f.activeStacks {
		if s.caller >= len(c.Frames)-1 || s.index >= len(c.Regs) {
			continue
		}
		cell, ok := c.Regs[s.index].X.(*Slot)
		if !ok || cell.X != s {
			continue
		}
		caller := &c.Frames[s.caller]
		if !s.done && caller.Fn.Code[caller.PC].Op == OpRangeClose {
			return c, caller
		}
	}
	panic("range function continued iteration after loop exit")
}

func (f *Func) rangeStep(top *Frame, r []Slot, in Instruction) {
	if in.Op == OpRangeOpen {
		caller := len(f.state.Frames) - 1
		state := &rangeState{caller: caller, index: top.Base + int(in.D)}
		state.owner = state
		if top.Fn.RangeCell != 0 {
			state.owner = loopState(r[top.Fn.RangeCell-1]).owner
		}
		r[in.D] = Slot{X: &Slot{X: state}}
		return
	}
	state := loopState(r[in.D])
	switch in.Op {
	case OpRangeEnter:
		state.source(f)
		if state.active {
			panic("range function called yield while the loop body was active")
		}
		state.active = true
	case OpRangeLeave:
		state.active = false
		state.done = !r[in.A].B
		state.exit = in.B
	case OpRangeClose:
		r[in.D].I = int(state.exit)
		state.done = true
		if state.active {
			panic("range function recovered a loop body panic and did not resume panicking")
		}
	}
}

// A dormant coroutine owns just its frames and registers. The active side
// uses the task's current group and budget, even across different host calls.
type callStack struct {
	Frames []Frame
	Regs   []Slot
	// Slot counts and frame indices fit in 32 bits.
	deferredSlots uint32
	firstCached   uint32 // lowest depth that may hold a cached child, or zero if clean
	frameLimit    int32
	parkedHosts   int32 // synchronous hosts on this stack alone
	Caller        *callStack
}

// The handle keeps its diagnostic label when the two stacks trade places.
type coroutine struct {
	stack callStack
	name  string
}

// A local stop captures the private task cell. A running producer already
// belongs to the active chain. Only a dormant producer points to itself.
func (stop *Closure) takeProducer() []Frame {
	for _, cell := range stop.cells {
		co, _ := captureCell(cell).X.(*coroutine)
		if co != nil && co.stack.Caller == &co.stack {
			frames := co.stack.Frames
			co.stack = callStack{}
			return frames
		}
	}
	return nil
}

// The private handle holds the other side of the transfer. While parked
// it contains the producer; while running it holds the consumer instead.
func (f *Func) switchStack(handle *Slot, entry any) bool {
	co, _ := handle.X.(*coroutine)
	if co == nil {
		env := entry.(*Closure)
		co = &coroutine{name: "iter.Pull"}
		if handle.X == true {
			co.name = "iter.Pull2"
		}
		co.stack.Regs = make([]Slot, env.Fn.Size)
		co.stack.Caller = &co.stack
		co.stack.Push(env.Fn, 0, 0)
		env.install(co.stack.Regs, false)
		handle.X = co
	}
	other := &co.stack
	if len(other.Frames) == 0 {
		return false
	}
	if entry != nil {
		if other.Caller != other {
			panic(co.name + ": next called again before yield")
		}
		slots := len(other.Regs)
		for s := &f.state.callStack; s != nil; s = s.Caller {
			slots += len(s.Regs)
		}
		// A suspended iter.Pull caller still counts against the task limit.
		// A new caller can resume the producer at a different depth.
		limit := f.state.framesLeft()
		if len(other.Frames) > limit || slots > MaxSlots {
			panic("script stack limit exceeded")
		}
		other.frameLimit = int32(limit)
		// A dormant producer can be resumed by a different call or task.
		f.rootState().callbacks += int(other.parkedHosts)
	} else if f.state.Caller != other {
		panic(co.name + ": yield called again before next")
	} else {
		f.rootState().callbacks -= int(f.state.parkedHosts)
	}
	f.state.callStack, *other = *other, f.state.callStack
	return true
}

func (s *callStack) restoreCaller() {
	c := s.Caller
	*s, *c = *c, callStack{}
}

func (f *Func) endStack() {
	f.state.restoreCaller()
	// A producer returning instead of yielding changes the suspended
	// caller's switch result to false. Its PC follows opSwitchStack.
	top := f.state.top()
	f.state.Regs[top.Base+int(top.Fn.Code[top.PC-1].D)].B = false
}
