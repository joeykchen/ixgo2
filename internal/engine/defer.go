package engine

import (
	"fmt"
	"go/token"
	"iter"
	"runtime"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine/trace"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Faults raised by script operations must satisfy runtime.Error after recover.
type runtimeFault string

func (e runtimeFault) Error() string { return string(e) }

func (runtimeFault) RuntimeError() {}

// Each registration freezes the callee and the evaluated argument block.
// Closures keep their captured cells, just as for an ordinary function call.
type deferred struct {
	previous *deferred
	fn       *Function
	env      *Closure
	args     []Slot
	dst      Reg
	guard    *libraryGuard
}

func (f *Func) enter(callee *Function, env *Closure, args []Slot, dst Reg, pc int) {
	if callee == nil {
		panic(nilPointerError{})
	}
	top := &f.state.Frames[len(f.state.Frames)-1]
	base := top.childBase()
	end := base + callee.Size
	if len(f.state.Frames) >= MaxCallFrames || end > MaxSlots {
		panic("script stack limit exceeded")
	}
	if end > len(f.state.Regs) {
		f.state.Regs = slices.Grow(f.state.Regs, end-len(f.state.Regs))[:end]
	}
	copy(f.state.Regs[base:], args)
	top.PC = pc
	f.state.Push(callee, base, dst)
	if env != nil {
		f.state.Frames[len(f.state.Frames)-1].env = env
		env.install(f.state.Regs[base:], false)
	}
}

// PanicError is an unrecovered script panic. Value is the active payload,
// even when a deferred call panicked while handling an earlier failure.
type PanicError struct {
	Position token.Position
	Function string
	Value    any
	Previous *PanicError
	frames   *[]DebugInfo
}

// Frames visits unwound frames from the failing instruction outward.
// Frames are recorded when SetUnhandledPanic is installed or the failing
// instruction has no source position. Snapshots do not retain live registers.
func (e *PanicError) Frames() iter.Seq[DebugInfo] {
	var frames []DebugInfo
	if e.frames != nil {
		frames = *e.frames
	}
	return slices.Values(frames)
}

func (e *PanicError) Error() string {
	return fmt.Sprintf("%s in %s: %s", e.Position, e.Function, e.Message())
}

// Message formats the active panic payload without its source location.
func (e *PanicError) Message() string { return panicMessage(e.Value) }

func panicMessage(v any) string {
	box, ok := v.(*scriptBox)
	if !ok {
		if nilHostPointer(v) {
			return fmt.Sprintf("(%T) 0x0", v)
		}
		return fmt.Sprint(v)
	}
	if !box.initialized() {
		return "<nil>"
	}
	name, k := box.typ.Name, box.typ.Kind
	switch {
	case k == Text:
		return fmt.Sprintf("%s(%q)", name, box.value.Text)
	case k.IsScalar():
		return fmt.Sprintf("%s(%v)", name, Value{box.value, k}.Interface())
	case k.IsAddress() && box.value.X == nil && box.value.I == 0:
		return "(" + name + ") 0x0"
	}
	// Never expose the instance or its private storage in diagnostics.
	return "(" + name + ")"
}

// Preserve the explicit nil argument across the Go runtime's panic boundary.
// A host error reports the original value. A recovering defer still needs a
// non-nil payload to distinguish panic(nil) from normal return.
func nonNilPanic(v any) any {
	if v == nil {
		return new(runtime.PanicNilError)
	}
	return v
}

type rawFrame struct {
	fn *Function
	pc int
}

// Propagate one frame at a time. A deferred function can recover a panic
// without discarding the continuation of the caller above its owner.
type scriptPanic struct {
	value            any
	origin           rawFrame
	rawFrames        []rawFrame // nil when the unwound frames are not requested
	previous, oldest *scriptPanic
	explicit         bool
	history          *trace.History
	propagate        any
	resume           int
}

// Only an escaping panic needs a detached diagnostic, including any
// earlier panics superseded by deferred calls. No pooled state escapes.
func (p *scriptPanic) materialize() *PanicError {
	var result *PanicError
	link := &result
	for ; p != nil; p = p.previous {
		err := &PanicError{Value: p.value}
		if len(p.rawFrames) > 0 {
			infos := make([]DebugInfo, len(p.rawFrames))
			for i, rf := range p.rawFrames {
				infos[i] = rf.fn.debugInfo(rf.pc)
			}
			err.frames = &infos
			if p.rawFrames[0] == p.origin {
				err.Position, err.Function = infos[0].Position, infos[0].Function
			}
		}
		if fn := p.origin.fn; fn != nil && err.Function == "" {
			err.Position = fn.Module.code.Files.Position(fn.sourcePos(p.origin.pc))
			err.Function = fn.Name
		}
		*link = err
		link = &err.Previous
	}
	return result
}

// Cache only a completed panic. A suspended coroutine or an earlier
// panic in a chain can still own a live one across calls to this Func.
func (f *Func) allocPanic(value any, origin rawFrame) *scriptPanic {
	p := f.state.freePanic
	if p == nil {
		p = &scriptPanic{}
	}
	f.state.freePanic = nil
	p.value, p.oldest, p.origin = value, p, origin
	// Synthetic adapters can lack a location before the host has a
	// chance to install an observer. Preserve their callers as well.
	if origin.fn == nil || f.state.Instance.onUnhandled == nil && origin.fn.sourcePos(origin.pc).IsValid() {
		p.rawFrames = nil
	} else if p.rawFrames == nil {
		p.rawFrames = make([]rawFrame, 0, 4)
	}
	return p
}

func (f *Func) releasePanic(p *scriptPanic) {
	if f.state.freePanic == nil {
		clear(p.rawFrames)
		*p = scriptPanic{rawFrames: p.rawFrames[:0]}
		f.state.freePanic = p
	}
}

func (f *Func) registerDefer(stack *callStack, owner *Frame, fn *Function, env *Closure, args []Slot, dst Reg) *deferred {
	if stack.deferredSlots+len(args)+1 > MaxSlots {
		panic("deferred call limit exceeded")
	}
	d := f.state.freeDefers
	if d == nil {
		d = &deferred{}
	} else {
		f.state.freeDefers = d.previous
		f.state.deferCacheLen -= 1 + cap(d.args)
	}
	*d = deferred{previous: owner.pending, fn: fn, env: env, args: append(d.args[:0], args...), dst: dst}
	owner.pending = d
	stack.deferredSlots += len(args) + 1
	return d
}

// The opaque cell belongs to a single library value. Reuse it across
// calls and allocate a wakeup channel only for contenders or a Once.
type libraryGuard struct {
	epoch      uint64
	wait       chan bool
	held, once bool
}

// Commit both the claim and its frame-scoped release within one VM step.
func (f *Func) acquire(fr *Frame, addr Slot, once bool) Slot {
	cell := f.location(addr, 0)
	g, _ := cell.X.(*libraryGuard)
	// RunInit invalidates suspended owners before their handles are
	// necessarily resumed. A stale owner must not release a new claim.
	epoch := f.state.Instance.epoch
	if g == nil || !once && g.epoch != epoch {
		g = &libraryGuard{once: once, epoch: epoch}
		cell.X = g
	} else if g.epoch != epoch {
		g.release()
	}
	if g.held || g.wait != nil {
		if g.wait == nil {
			g.wait = make(chan bool)
		}
		return Slot{X: g.wait}
	}
	d := f.registerDefer(&f.state.callStack, fr, nil, nil, nil, 0)
	d.guard = g
	g.held = true
	if once {
		g.wait = make(chan bool)
	}
	return Slot{}
}

func (g *libraryGuard) release() {
	if g == nil || !g.held {
		return
	}
	g.held = false
	if g.wait != nil {
		close(g.wait)
		if !g.once {
			g.wait = nil
		}
	}
}

// Limit retained storage after unusually deep defer chains. Argument
// slots may hold host values or closures even after the call returns.
func (f *Func) freeDefer(d *deferred) {
	const maxCachedSlots = 128
	slots := 1 + cap(d.args)
	if f.state.deferCacheLen+slots > maxCachedSlots {
		return
	}
	clear(d.args)
	*d = deferred{previous: f.state.freeDefers, args: d.args[:0]}
	f.state.freeDefers = d
	f.state.deferCacheLen += slots
}

// Both register layouts and direct script panics abandon pending call
// optimizations and start unwinding at the faulting instruction.
func (f *Func) raiseFault(pc int, v any, inAdapter bool) {
	f.state.Cache.Reset()
	if len(f.state.Frames) == 0 {
		panic(v)
	}
	top := &f.state.Frames[len(f.state.Frames)-1]
	if p, ok := v.(*scriptPanic); ok && inAdapter {
		f.unwindFrame(top, p, pc)
		return
	}
	failure := f.scriptFault(top.Fn, pc, v)
	if f.PropagateHostPanics && (inAdapter || top.Fn.Code[pc].Op == vm.Host) {
		failure.propagate = v
	}
	f.unwindFrame(top, failure, pc)
}

func (f *Func) unwindFrame(fr *Frame, p *scriptPanic, pc int) {
	end := len(fr.Fn.Code) - 1
	fr.PC = end
	if p == nil {
		// Goexit supersedes an active script panic but never swallows a
		// host cancellation that the caller requested to propagate.
		fr.exiting = true
		if fr.fault != nil && fr.fault.propagate == nil {
			f.releasePanic(fr.fault)
			fr.fault = nil
		}
		return
	}
	// Record only the frames crossed by the fault. A local recover in a
	// deeply recursive call must not copy the entire suspended stack.
	if p.rawFrames != nil {
		p.rawFrames = append(p.rawFrames, rawFrame{fr.Fn, pc})
	}
	p.resume = int(fr.Fn.Code[end].D)
	if old := fr.fault; old != nil {
		p.resume = old.resume
		// A deferred call can already be unwinding nested panics. Append
		// the owner's chain without replacing the deferred call's history.
		p.oldest.previous, p.oldest = old, old.oldest
		if old.propagate != nil {
			p.propagate = old.propagate
		}
	} else if fr.Fn.Code[pc].Op == OpDrain {
		// This return has already evaluated and saved its results.
		p.resume = pc
	}
	if fr.exiting {
		// Recovering a deferred panic resumes Goexit, not an ordinary return.
		p.resume = end
	}
	fr.fault = p
}

// Drop a frame after its defers have drained. The caller resumes unwinding,
// unless a host callback owns the panic or this is the last frame.
func (f *Func) popUnwind(top *Frame) error {
	failure := top.fault
	top.fault, top.history, top.env = nil, nil, nil
	f.state.Frames = f.state.Frames[:len(f.state.Frames)-1]
	if len(f.state.Frames) == 0 && f.state.Caller != nil {
		f.endStack()
	}
	if len(f.state.Frames) != 0 {
		parent := &f.state.Frames[len(f.state.Frames)-1]
		cause := parent.callPC(top)
		if failure != nil && failure.propagate == nil && !top.exiting && parent.Fn.Code[cause].Op == OpHostCallback {
			parent.callbackCell(f.state.Regs).X.(*callbackSession).fail(failure)
			return nil
		}
		parent.exiting = parent.exiting || top.exiting
		f.unwindFrame(parent, failure, cause)
		return nil
	}
	if failure == nil {
		return ErrGoexitDeadlock
	}
	if failure.propagate != nil {
		v := failure.propagate
		f.releasePanic(failure)
		// The last frame is already off the stack and this panic bypasses
		// the normal exit notification in observed.
		f.leaveFrame(top)
		panic(v)
	}
	err := failure.materialize()
	f.reportUnhandled(top.Fn, err, failure.explicit)
	f.releasePanic(failure)
	return err
}

func (f *Func) recoverValue(skip int) any {
	// A deferred method can pass through one or more receiver adapters.
	// Skip a synthetic builtin wrapper first, then transparent method wrappers.
	i := len(f.state.Frames) - 1 - skip
	if i < 0 || f.state.Frames[i].fault != nil {
		return nil
	}
	for i > 0 && f.state.Frames[i-1].Fn.MethodWrap {
		i--
	}
	if i <= 0 || !f.state.Frames[i].deferred {
		return nil
	}
	parent := &f.state.Frames[i-1]
	p := parent.fault
	if p == nil || p.propagate != nil {
		return nil
	}
	parent.fault = nil
	parent.PC = p.resume
	val := nonNilPanic(p.value)
	f.releasePanic(p)
	return val
}

// A bound os.Exit discards every task without running script defers.
// Preserve a host cancellation even if its defer switched tasks or stacks.
func (f *Func) exit(code int) error {
	defer f.discard()
	for stack := range f.activeStacks {
		for i := range stack.Frames {
			if p := stack.Frames[i].fault; p != nil && p.propagate != nil {
				panic(p.propagate)
			}
		}
	}
	return &ExitError{Code: code}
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
	Frames        []Frame
	Regs          []Slot
	deferredSlots int
	Caller        *callStack
}

// The handle keeps its diagnostic label when the two stacks trade places.
type coroutine struct {
	stack callStack
	name  string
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
		depth, slots := len(other.Frames), len(other.Regs)
		for s := &f.state.callStack; s != nil; s = s.Caller {
			depth += len(s.Frames)
			slots += len(s.Regs)
			if depth > MaxCallFrames || slots > MaxSlots {
				panic("script stack limit exceeded")
			}
		}
	} else if f.state.Caller != other {
		panic(co.name + ": yield called again before next")
	}
	f.state.callStack, *other = *other, f.state.callStack
	return true
}

func (f *Func) endStack() {
	c := f.state.Caller
	f.state.callStack, *c = *c, callStack{}
	// A producer returning instead of yielding changes the suspended
	// caller's switch result to false. Its PC follows opSwitchStack.
	top := &f.state.Frames[len(f.state.Frames)-1]
	f.state.Regs[top.Base+int(top.Fn.Code[top.PC-1].D)].B = false
}

func (f *Func) abandon(stops []func()) []func() {
	for {
		for j := len(f.state.Frames) - 1; j >= 0; j-- {
			f.leaveFrame(&f.state.Frames[j])
			if stop := f.state.Frames[j].takeCallbackStop(f.state.Regs); stop != nil {
				stops = append(stops, stop)
			}
		}
		if f.state.Caller == nil {
			f.restorePosition(0)
			return stops
		}
		f.endStack()
	}
}
