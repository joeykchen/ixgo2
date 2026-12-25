package engine

import (
	"go/token"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/engine/trace"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// DebugInfo identifies the instruction and enclosing function declaration.
// PC is a virtual program counter.
type DebugInfo struct {
	Position    token.Position
	Declaration token.Position
	Function    string
	PC          uintptr
	// IsAddr reports an address expression. Its value is a detached snapshot.
	IsAddr   bool
	Expr     any
	pos      token.Pos
	snapshot *debugValue
}

func (d *DebugInfo) String() string { return d.Name() }

func DebugSnapshot(d *DebugInfo) any {
	v := d.snapshot
	if v.owner != nil {
		return v.owner.debugClosure(v.value.(*Closure))
	}
	return v.value
}

type DebugRef = bytecode.DebugRef[Kind]

// The cache is separate from the program. Keeping a scalar event must
// not retain the executing instance or the rest of its bytecode.
type debugDeclarations struct {
	mu    sync.Mutex
	byPos map[token.Pos][]debugObject
}

type debugObject struct {
	ref    DebugRef
	object any
}

// Instantiations may share a declaration position. Conversely, repeated uses
// of a single declaration have distinct signature pointers after decoding.
func (o debugObject) matches(r *DebugRef) bool {
	a, b := o.ref.Signature, r.Signature
	return o.ref.Name == r.Name && o.ref.Basic == r.Basic && o.ref.Function == r.Function &&
		(a == b || a != nil && b != nil && slices.Equal(a.Params, b.Params) && slices.Equal(a.Results, b.Results))
}

// DebugDeclaration materializes only the requested declaration. A nil
// decoder checks the cache without constructing a Go object.
func DebugDeclaration(d *DebugInfo, decode func(DebugRef) any) any {
	if d == nil || d.snapshot == nil || d.snapshot.Name == "" {
		return nil
	}
	cache, r := d.snapshot.declarations, d.snapshot.DebugRef
	cache.mu.Lock()
	defer cache.mu.Unlock()
	entries := cache.byPos[r.Decl]
	for _, entry := range entries {
		if entry.matches(r) {
			return entry.object
		}
	}
	if decode == nil {
		return nil
	}
	if cache.byPos == nil {
		cache.byPos = make(map[token.Pos][]debugObject)
	}
	obj := decode(*r)
	cache.byPos[r.Decl] = append(entries, debugObject{*r, obj})
	return obj
}

type PanicInfo struct {
	DebugInfo
	Value     any
	CommaOK   bool
	Unhandled bool
}

// Message formats the current panic payload without its source location.
func (p *PanicInfo) Message() string { return panicMessage(p.Value) }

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
	selected     []bool
}

func (h *funcHooks) watches(fn *Function) bool {
	if h == nil {
		return false
	}
	if fn.Module == h.program && int(fn.ID) < len(h.selected) {
		return h.selected[fn.ID]
	}
	return h.names == nil || h.names[fn.Name]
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
	if len(names) != 0 && i.program != nil {
		h.names = make(map[string]bool, len(names))
		for _, name := range names {
			h.names[name] = true
		}
		h.program = i.program
		h.selected = make([]bool, len(i.program.code.Funcs))
		for j, fn := range i.program.code.Funcs {
			h.selected[j] = h.names[fn.Name]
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
	if f.state.Instance.onPanic != nil && !explicit {
		f.observePanic(PanicInfo{
			DebugInfo: entry.debugInfo(-1),
			Unhandled: true, Value: p.Value,
		})
	}
	if hook := f.state.Instance.onUnhandled; hook != nil {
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

func (fn *Function) debugInfo(pc int) DebugInfo {
	pos := fn.sourcePos(pc)
	return DebugInfo{
		Position:    fn.Module.code.Files.Position(pos),
		Declaration: fn.Module.code.Files.Position(fn.Entry),
		Function:    fn.Name,
		PC:          trace.PC(fn.ID, pc),
		pos:         pos,
	}
}

func (f *Func) scriptFault(fn *Function, pc int, v any) *scriptPanic {
	op := fn.Code[pc].Op
	// A host function passed as a value uses a synthetic frame. Charge
	// the fault to its caller and notify the observer only if it escapes.
	transparent := fn.HostWrap && len(f.state.Frames) > 1
	owner := fn
	where := pc
	if transparent {
		j := len(f.state.Frames) - 1
		caller := &f.state.Frames[j-1]
		owner, where = caller.Fn, caller.callPC(&f.state.Frames[j])
	}
	fault := f.allocPanic(v, rawFrame{owner, where})
	fault.history = f.panicTrace(pc)
	fault.explicit = op == OpPanic
	if f.state.Instance.onPanic == nil || transparent {
		return fault
	}
	switch op {
	case vm.IDiv, vm.IRem, vm.Shl, vm.Shr, opUDiv, opURem, opUShr, OpInterfaceEqual:
		// Arithmetic and comparison faults reach defers without an
		// instruction callback. Report only those that escape recovery.
		return fault
	}
	fault.value = f.observePanic(PanicInfo{DebugInfo: owner.debugInfo(where), Value: v})
	// Compare interface identity, not values. The original payload may
	// be a slice or map and a replacement can have identical contents.
	fault.explicit = fault.explicit && reflect.ValueOf(v) == reflect.ValueOf(fault.value)
	return fault
}

func (f *Func) observePanic(info PanicInfo) any {
	defer f.observerFailed()
	v := info.Value
	allow := !info.CommaOK && !info.Unhandled
	f.state.Instance.onPanic(&info)
	if allow && info.Value != nil {
		return info.Value
	}
	return v
}

// Only observed calls need to stop at individual instructions or frame boundaries.
func (f *Func) dispatch(remaining *int, result *Value) error {
	i := f.state.Instance
	t := i.program.code.Tracker
	if i.debug == nil && i.hooks == nil && t == nil {
		return ExecuteBatch(f, remaining, result, nil)
	}
	return f.observed(remaining, result, t)
}

func (f *Func) observed(remaining *int, result *Value, t *trace.ExecutionTracker) error {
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
		if f.state.Instance.debug == nil && f.state.Instance.hooks == nil && t == nil {
			return ExecuteBatch(f, remaining, result, nil)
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
			d = fr.Fn.debugInfo(fr.PC)
			if t != nil && fr.PC < int(fr.Fn.BodyEnd) {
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
		if f.state.Instance.interrupt.Stopped() {
			return ErrBudget
		}
		var park bool
		unused := limit
		err := ExecuteBatch(f, &unused, result, &park)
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
		if err != ErrBudget {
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

func (p *Program) lookupPC(pc uintptr, out []Slot) {
	clear(out[:5])
	if pc == trace.PanicPC {
		out[0].Text, out[1].Text, out[2].I, out[3].I, out[4].I = "runtime.gopanic", "runtime/panic.go", 1, trace.PanicPC, 1
		return
	}
	index, offset := trace.DecodePC(pc)
	if index < 0 || index >= len(p.code.Funcs) {
		return
	}
	fn := p.code.Funcs[index]
	if offset >= len(fn.Locations) {
		return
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
	out[0].Text, out[1].Text, out[2].I = fn.Qualified, where.Filename, where.Line
	out[3].I, out[4].I = int(trace.PC(fn.ID, -1)), p.code.Files.Position(fn.Entry).Line
	if fn.MethodWrap {
		out[1].Text, out[2].I, out[4].I = "<autogenerated>", 1, 1
	} else if offset >= int(fn.BodyEnd) && fn.Code[offset].Op != OpDrain {
		// Only a deferred call can observe the source position of an implicit return.
		out[2].I = 0
	}
}

// Calls save the next PC. Deferred calls resume at the same drain instruction.
func (f *Frame) callPC(child *Frame) int {
	if child.deferred {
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
		if !visit(trace.PC(fr.Fn.ID, pc)) {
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

// Stack returns a snapshot of this task's live script frames, innermost
// first. The top frame points to the observed instruction inside a hook,
// or the next instruction when suspended. Call only from a
// debug hook for this task or when execution is suspended or idle.
func (f *Func) Stack() []DebugInfo {
	if len(f.state.Frames) == 0 {
		return nil
	}
	pc := f.state.Frames[len(f.state.Frames)-1].PC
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

// Debug hooks and Stack share one snapshot. Do not retain a VM register
// or an instance for a scalar value. Only a closure needs its owner.
type debugValue struct {
	*DebugRef
	declarations *debugDeclarations
	value        any
	owner        *Instance
}

func (fr *Frame) debugOperand() *DebugRef {
	refs := fr.Fn.Refs
	j := sort.Search(len(refs), func(i int) bool { return int(refs[i].PC) >= fr.PC })
	if j == len(refs) || int(refs[j].PC) != fr.PC {
		return nil
	}
	return &refs[j]
}

func (f *Func) debugRead(fr *Frame, r *DebugRef) *debugValue {
	if r == nil {
		return nil
	}
	d := &debugValue{DebugRef: r, declarations: fr.Fn.Module.debug}
	if !d.isVariable() {
		return d
	}
	// Word code can zero a local of any type, but only assign numbers or booleans.
	var raw Slot
	if f.state.Words == nil {
		raw = f.state.Regs[fr.Base+int(r.Src)]
	} else if k := r.Kind.StorageKind(); k.wordKind() {
		raw = unpackWord(f.state.Words[fr.Base+int(r.Src)], k).slot
	}
	if r.Address {
		cell, ok := raw.X.(*Slot)
		if !ok || cell == nil {
			return nil
		}
		raw = storage.Read(*cell)
	}
	if r.Kind == Callable {
		if cl, ok := raw.X.(*Closure); ok && cl != nil {
			d.owner, d.value = f.state.Instance, cl
		}
	} else {
		d.value = Value{raw, r.Kind}.Interface()
		if r.Address {
			v := reflect.ValueOf(d.value)
			ptr := reflect.New(v.Type())
			ptr.Elem().Set(v)
			d.value = ptr.Interface()
		}
	}
	return d
}

func (i *Instance) debugClosure(cl *Closure) any {
	t, err := cl.Fn.goSignature()
	if err != nil {
		return nil
	}
	return cl.Fn.reflectFunc(t, func(args []Value) Value { return i.callClosure(cl, args) })
}

func (r *debugValue) isVariable() bool { return !r.Function && r.Name != "" }

// Name returns the source object's unqualified name.
func (d *DebugInfo) Name() string {
	if d == nil || d.snapshot == nil {
		return ""
	}
	return d.snapshot.Name
}

// Register returns the frame-local register holding the observed value.
// Slots may be reused after the instruction. Missing operands and direct
// functions have no source register and return -1.
func (d *DebugInfo) Register() int {
	if d != nil && d.snapshot != nil && d.snapshot.isVariable() {
		return int(d.snapshot.Src)
	}
	return -1
}

// Pos reports the source operand's position, falling back to the instruction.
func (d *DebugInfo) Pos() token.Pos {
	if d == nil {
		return token.NoPos
	}
	if d.snapshot != nil {
		return d.snapshot.Pos
	}
	return d.pos
}

// FunctionName returns the enclosing script function.
func (d *DebugInfo) FunctionName() string {
	if d == nil {
		return ""
	}
	return d.Function
}

// FunctionName returns the script function containing the failed operation.
func (p *PanicInfo) FunctionName() string {
	if p == nil {
		return ""
	}
	return p.Function
}
