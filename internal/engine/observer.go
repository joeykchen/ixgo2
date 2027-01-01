package engine

import (
	"fmt"
	"go/token"
	"path/filepath"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine/trace"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// SetDebug registers a hook called once per instruction, including
// retries of suspended operations. Hooks run before execution except for
// in-place scalar updates, which report the result after execution.
// Pass nil to stop observing. Hooks run on the calling goroutine.
// Do not reenter the instance. A panic in either
// observer aborts the active invocation and propagates to the host.
func (i *Instance) SetDebug(hook func(DebugInfo)) { i.debug = hook; i.updateElide() }

type funcHooks struct {
	enter, leave func(DebugInfo)
	names        map[string]bool
	program      *Program
	selected     []hookSelection
}

// Keep hook state local to this instance. A watched helper prevents the
// enclosing shortcut without generating events for its caller.
type hookSelection uint8

const (
	watchFrame hookSelection = 1 << iota
	watchChild
	watchChain
)

func (h *funcHooks) local(fn *Function) bool {
	return !fn.nativeCallback && fn.Module == h.program && int(fn.ID) < len(h.selected)
}

func (h *funcHooks) watches(fn *Function) bool {
	if h == nil || fn == nil {
		return false
	}
	if h.local(fn) {
		return h.selected[fn.ID]&watchFrame != 0
	}
	return h.names == nil || h.names[fn.Name]
}

// The name index must be complete before checking forward calls.
// Only callers with a watched chain need per-site checks during execution.
func (h *funcHooks) index(p *Program) {
	h.program = p
	h.selected = make([]hookSelection, len(p.code.Funcs))
	for j, fn := range p.code.Funcs {
		if h.names[fn.Name] {
			h.selected[j] = watchFrame
		}
	}
	for j, fn := range p.code.Funcs {
		if h.watchesChild(fn) {
			h.selected[j] |= watchChild
		}
		if fn.fusedCalls == nil {
			continue
		}
		for k := range fn.chains {
			if h.watchesChain(&fn.chains[k]) {
				h.selected[j] |= watchChain
				break
			}
		}
	}
}

func (h *funcHooks) watchesChild(fn *Function) bool {
	switch fn.FastKind {
	case fastGuardExit:
		g := fn.GuardExit
		if g.scope != nil {
			return g.scope.observed(h)
		}
		return h.watches(g.getter)
	case fastSetter:
		return h.watches(fn.setter.guardFn)
	case fastHostLeaf, fastHostMethod:
		return h.watchesHostLeaf(fn.HostLeaf)
	}
	return false
}

func (h *funcHooks) watchesHostLeaf(p *hostLeaf) bool {
	return p != nil && (h.watches(p.target) || h.watches(p.guardFn))
}

func (h *funcHooks) watchesChain(c *hostChain) bool {
	if h.watchesHostLeaf(c.first) {
		return true
	}
	if s := c.setter; s != nil {
		return h.watches(s.target) || h.watches(s.guardFn)
	}
	return h.watchesHostLeaf(&c.last)
}

// A batch that starts outside a watched frame can run until the next
// watched call. Leaving a watched frame must always notify the observer.
func (f *Func) batchHooks(parked *bool) *funcHooks {
	if parked != nil && !f.state.top().observed {
		return f.state.Instance.hooks
	}
	return nil
}

func (h *funcHooks) stopBatch(fn *Function, parked *bool, progressed bool) bool {
	return parked != nil && progressed && (*parked || h == nil || h.watches(fn))
}

// SetFuncHook observes entry and exit of script frames, including unwinding.
// Hooks receive the function declaration. Install them on an idle instance
// and pass two nil functions to disable them.
func (i *Instance) SetFuncHook(enter, leave func(DebugInfo)) {
	i.SetFuncHookFor(nil, enter, leave)
}

// SetFuncHookFor restricts SetFuncHook to exact DebugInfo.Function names.
// An empty list selects all functions. Unselected leaves may still be inlined.
// As with SetFuncHook, install or replace the hooks on an idle instance.
func (i *Instance) SetFuncHookFor(names []string, enter, leave func(DebugInfo)) {
	i.hooks = nil
	if enter == nil && leave == nil {
		i.updateElide()
		return
	}
	h := &funcHooks{enter: enter, leave: leave}
	if len(names) != 0 {
		h.names = make(map[string]bool, len(names))
		for _, name := range names {
			h.names[name] = true
		}
		if i.program != nil {
			h.index(i.program)
		}
	}
	i.hooks = h
	i.updateElide()
}

// SetPanic registers a hook for script faults, failed comma-ok assertions
// and errors escaping script tasks. Binary operation faults are reported
// only if not recovered. Pass nil to stop observing.
func (i *Instance) SetPanic(hook func(*PanicInfo)) { i.onPanic = hook; i.updateElide() }

// SetUnhandledPanic observes the final panic after the script's deferred
// calls have run. Explicit panics and runtime faults are reported once, at
// the original faulting instruction, even when a retained callback must
// propagate the raw payload to Go. Recovered panics and exits are omitted.
// The hook is independent of SetPanic. Use nil to remove it.
func (i *Instance) SetUnhandledPanic(hook func(PanicError)) { i.onUnhandled = hook }

func (f *Func) reportUnhandled(entry *Function, p *PanicError, explicit bool) {
	// Program exits use the same unwinder but have no faulting instruction.
	if _, exit := p.Value.(programExit); exit {
		return
	}
	i := f.state.Instance
	if i.onPanic != nil && !explicit {
		f.observePanic(PanicInfo{
			DebugInfo: entry.debugInfo(-1),
			Unhandled: true, Value: p.Value,
		})
	}
	if hook := i.onUnhandled; hook != nil {
		defer f.observerFailed()
		hook(*p)
	}
}

// A panic in a host observer must not restart the same callback on unwind.
func (f *Func) observerFailed() {
	if p := recover(); p != nil {
		f.discard()
		panic(p)
	}
}

// PC -1 denotes the function declaration. Other positions point to a
// bytecode instruction, as in runtime.Callers.
func (fn *FunctionDebug) sourcePos(pc int) token.Pos {
	if pc < 0 {
		return fn.Entry
	}
	return fn.Locations[pc]
}

func (fn *Function) virtualPC(pc int) uintptr {
	if fn.nativeCallback {
		return trace.CallbackPC
	}
	return trace.PC(fn.ID, pc)
}

func (fn *Function) debugInfo(pc int) DebugInfo {
	pos := fn.sourcePos(pc)
	return DebugInfo{
		Position:    fn.Module.code.Files.Position(pos),
		Declaration: fn.Module.code.Files.Position(fn.Entry),
		Function:    fn.Name,
		PC:          fn.virtualPC(pc),
		pos:         pos,
	}
}

func (i *Instance) needsObservation(t *trace.ExecutionTracker) bool {
	return i.debug != nil || i.hooks != nil || t != nil
}

// Only observed calls need to stop at individual instructions or frame boundaries.
func (f *Func) dispatch(remaining *int, result *Value, poll *vm.Poll) error {
	i := f.state.Instance
	t := i.program.code.Tracker
	if !i.needsObservation(t) {
		return f.executeBatch(remaining, result, nil, poll)
	}
	return f.observed(remaining, result, t, poll)
}

func (f *Func) observed(remaining *int, result *Value, t *trace.ExecutionTracker, poll *vm.Poll) error {
	// A resumed invocation may have acquired observers since its first batch.
	// The live registers still own the original storage.
	f.state.locals = nil
	if trace.Enabled(t) {
		var worker uint64
		f.state.activity, worker = trace.Attach(t, f.state.activity, f.running.Load())
		defer trace.Detach(t, worker)
	}
	defer f.observerFailed()
	for {
		if t != nil && !trace.Enabled(t) {
			t = nil
			f.state.activity = nil
		}
		if !f.state.Instance.needsObservation(t) {
			return f.executeBatch(remaining, result, nil, poll)
		}
		if *remaining <= 0 {
			return ErrBudget
		}
		depth, caller := len(f.state.Frames), f.state.Caller
		fr := &f.state.Frames[depth-1]
		if h := f.state.Instance.hooks; !fr.observed && h.watches(fr.Fn) {
			fr.observed = true
			if h.enter != nil {
				h.enter(fr.Fn.debugInfo(-1))
			}
		}
		// Frame hooks need no instruction positions between calls.
		hook := f.state.Instance.debug
		limit := *remaining
		var d DebugInfo
		if hook != nil || t != nil {
			limit = 1
			fn := fr.Fn
			track := t != nil && fr.PC < int(fn.BodyEnd)
			if hook != nil {
				d = fn.debugInfo(fr.PC)
			} else if track {
				d.Position = fn.Module.code.Files.Position(fn.sourcePos(fr.PC))
			}
			if track {
				f.state.activity.Line(depth, d.Position)
			}
		}
		var operand *DebugRef
		if hook != nil {
			operand = fr.debugOperand()
			if operand == nil || !operand.After {
				f.observe(fr, d, hook, operand)
				hook = nil
			}
		}
		if poll.Stopped() {
			return ErrBudget
		}
		var park bool
		unused := limit
		err := f.executeBatch(&unused, result, &park, poll)
		if hook != nil {
			if err != ErrBudget {
				// A failed assignment has a position but no new value.
				failed := new(DebugRef)
				failed.Pos, failed.PC = d.pos, operand.PC
				operand = failed
			}
			f.observe(fr, d, hook, operand)
		}
		*remaining -= limit - unused
		// Suspended frames retain their entry marker. A stack switch parks
		// the frame, while a producer returning restores its consumer.
		if !park && (caller != f.state.Caller || len(f.state.Frames) < depth) {
			f.leaveFrame(fr)
		}
		f.restorePosition(len(f.state.Frames))
		if err != ErrBudget || poll.Stopped() {
			return err
		}
	}
}

func (f *Func) restorePosition(depth int) {
	if s := f.state.activity; s != nil {
		if depth == 0 {
			f.state.activity = nil
		}
		s.Restore(depth)
	}
}

func (f *Func) leaveFrame(fr *Frame) {
	if leave := f.takeLeave(fr); leave != nil {
		leave(fr.Fn.debugInfo(-1))
	}
}

// Both normal returns and cancellation consume the entry marker before
// delivering the matching exit, even if the hook panics.
func (f *Func) takeLeave(fr *Frame) func(DebugInfo) {
	if !fr.observed {
		return nil
	}
	fr.observed = false
	if h := f.state.Instance.hooks; h != nil {
		return h.leave
	}
	return nil
}

func (f *Func) observe(fr *Frame, d DebugInfo, hook func(DebugInfo), r *DebugRef) {
	if v := f.debugRead(fr, r); v != nil {
		d.snapshot, d.IsAddr = v, v.Address
		f.state.observing = v
		defer func() { f.state.observing = nil }()
	}
	hook(d)
}

func (p *Program) lookupPC(pc uintptr, out []Slot) (*Function, int) {
	clear(out[:5])
	if pc == trace.PanicPC {
		out[0], out[1], out[2].I, out[3].I, out[4].I = vm.Str("runtime.gopanic"), vm.Str("runtime/panic.go"), 1, trace.PanicPC, 1
		return nil, 0
	}
	index, offset := trace.DecodePC(pc)
	if index < 0 || index >= len(p.code.Funcs) {
		return nil, 0
	}
	fn := p.code.Funcs[index]
	if offset >= len(fn.Locations) {
		return nil, 0
	}
	pos := fn.sourcePos(offset)
	where := p.code.Files.Position(pos)
	// The scanner resolves relative //line filenames against the physical
	// source directory. Caller reports the directive's own filename.
	if where.Filename == "" {
		where.Filename = "??"
	} else if file := p.code.Files.File(pos); file != nil && file.Name() != where.Filename && !filepath.IsAbs(where.Filename) {
		dir, _ := filepath.Split(file.Name())
		where.Filename = strings.TrimPrefix(where.Filename, dir)
	}
	out[0], out[1], out[2].I = vm.Str(fn.Qualified), vm.Str(where.Filename), where.Line
	out[3].I, out[4].I = int(fn.virtualPC(-1)), p.code.Files.Position(fn.Entry).Line
	if fn.MethodWrap {
		out[1], out[2].I, out[4].I = vm.Str("<autogenerated>"), 1, 1
	} else if offset >= int(fn.BodyEnd) && fn.Code[offset].Op != OpDrain {
		// Only a deferred call can observe the source position of an implicit return.
		out[2].I = 0
	}
	return fn, offset
}

// Calls save the next PC. Deferred calls resume at the same drain instruction.
func (f *Frame) callPC(child *Frame) int {
	if child.deferred != 0 || f.host != nil && f.host.plain {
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

func (f *Func) walkPCs(pc int, visit func(uintptr) bool) *trace.History {
	var history *trace.History
	f.walkFrames(pc, func(fr *Frame, pc int) bool {
		if !visit(fr.Fn.virtualPC(pc)) {
			return false
		}
		history = fr.history
		return history == nil
	})
	return history
}

func (f *Func) panicTrace(pc int) *trace.History {
	if !f.state.Instance.program.code.Tracing {
		return nil
	}
	var frames []uintptr
	outer := f.walkPCs(pc, func(addr uintptr) bool {
		frames = append(frames, addr)
		return true
	})
	return outer.AddPanic(frames)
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
	f.walkPCs(pc, write).Walk(write)
	return n
}

// Only the current group belongs to the script caller. Its active task
// reports the calling instruction; peers resume at their saved PC.
func (f *Func) writeStack(pc int, dst []byte, all bool) int {
	if len(dst) == 0 {
		return 0
	}
	n := f.writeTask(dst, pc, true)
	if !all {
		return n
	}
	for _, peer := range f.tasks() {
		if n == len(dst) {
			break
		}
		if peer != f && len(peer.state.Frames) != 0 {
			n += peer.writeTask(dst[n:], peer.state.top().PC, false)
		}
	}
	return n
}

func (f *Func) writeTask(dst []byte, pc int, current bool) int {
	prefix, state := "\n", "runnable"
	if current {
		prefix, state = "", "running"
	} else if f.state.parked {
		state = "waiting"
	}
	line := fmt.Appendf(nil, "%sgoroutine %d [%s]:\n", prefix, f.state.taskID+1, state)
	n := copy(dst, line)
	if n == len(dst) {
		return n
	}
	skip := current // the active frame is the runtime.Stack wrapper
	write := func(addr uintptr) bool {
		if skip {
			skip = false
			return true
		}
		var loc [5]Slot
		fn, offset := f.state.Instance.program.lookupPC(addr, loc[:])
		name, args := loc[0].Text(), ""
		switch {
		case addr == trace.PanicPC:
			name, args = "panic", "..."
		case fn == nil || fn.HostWrap || fn.MethodWrap:
			return true
		case len(fn.Params) > 0:
			args = "..."
		}
		line = fmt.Appendf(line[:0], "%s(%s)\n\t%s:%d +%#x\n", name, args, loc[1].Text(), loc[2].I, offset)
		n += copy(dst[n:], line)
		return n < len(dst)
	}
	f.walkPCs(pc, write).Walk(write)
	return n
}

// Stack returns a snapshot of this task's live script frames, innermost
// first. The top frame points to the observed instruction inside a hook,
// or the next instruction when suspended. Call only from a
// debug hook for this task or when execution is suspended or idle.
func (f *Func) Stack() []DebugInfo {
	if len(f.state.Frames) == 0 {
		return nil
	}
	pc := f.state.top().PC
	if v := f.state.observing; v != nil {
		pc = int(v.PC)
	}
	frames := make([]DebugInfo, 0, len(f.state.Frames))
	f.walkFrames(pc, func(fr *Frame, pc int) bool {
		frames = append(frames, fr.Fn.debugInfo(pc))
		return true
	})
	if v := f.state.observing; v != nil {
		frames[0].snapshot, frames[0].IsAddr = v, v.Address
	}
	return frames
}
