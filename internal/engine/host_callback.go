package engine

import (
	"fmt"
	"go/token"
	"iter"
	"reflect"
	"runtime"

	"github.com/joeykchen/ixgo2/internal/vm"
)

// Callback hosts are parked whenever they reenter the script. The script
// runs on the original VM stack with its remaining instruction budget.
type callbackRequest struct {
	target *Closure // nil requests an asynchronous wait on args[0]
	args   []Slot
}

type callbackInvoker struct {
	instance *Instance
	call     func(*Closure, []Slot) []Slot
}

func callbackTarget(v Slot) *Closure {
	target, _ := v.X.(*Closure)
	return target
}

func (invoke callbackInvoker) void(v Slot) func() {
	target := callbackTarget(v)
	if target == nil {
		return nil
	}
	return func() { invoke.call(target, nil) }
}

func (invoke callbackInvoker) unary(v Slot) func(int) int {
	target := callbackTarget(v)
	if target == nil {
		return nil
	}
	var arg [1]Slot
	return func(n int) int {
		arg[0] = vm.Integer(n)
		return invoke.call(target, arg[:])[0].I
	}
}

func (invoke callbackInvoker) factory(v Slot) func() any {
	target := callbackTarget(v)
	if target == nil {
		return nil
	}
	return func() any { return invoke.call(target, nil)[0].X }
}

type factoryWithArgs = func(func() any, []any)

type callbackFunc func([]Slot, callbackInvoker, []Slot)
type CallbackHost struct {
	Origin HostOrigin
	run    callbackFunc
	direct HostInvoker
	layout *hostLayout
	Method *Function
	async  bool
}

// Use the session result for both directions. A host may invoke its callback
// repeatedly, transform its return value or return without calling it.
func resultCallback[T any](fn func(func() T) T, get func(Slot) T, put func(T) Slot) callbackFunc {
	return func(args []Slot, invoke callbackInvoker, result []Slot) {
		var next func() T
		if cl, _ := args[0].X.(*Closure); cl != nil {
			next = func() T { return get(invoke.call(cl, nil)[0]) }
		}
		result[0] = put(fn(next))
	}
}

func callbackAdapter(v any) callbackFunc {
	switch fn := v.(type) {
	case func(func() bool) bool:
		return resultCallback(fn, func(v Slot) bool { return v.B }, vm.Boolean)
	case func(func() int) int:
		return resultCallback(fn, func(v Slot) int { return v.I }, vm.Integer)
	case func(func()):
		return func(args []Slot, call callbackInvoker, _ []Slot) { fn(call.void(args[0])) }
	case func(func(int) int) int:
		return func(args []Slot, call callbackInvoker, result []Slot) {
			result[0] = vm.Integer(fn(call.unary(args[0])))
		}
	case func(func(int) int):
		return func(args []Slot, call callbackInvoker, _ []Slot) { fn(call.unary(args[0])) }
	case func(func() any):
		return func(args []Slot, call callbackInvoker, _ []Slot) { fn(call.factory(args[0])) }
	case factoryWithArgs:
		return func(args []Slot, call callbackInvoker, _ []Slot) { fn(call.factory(args[0]), sliceOf[any](args[1].X)) }
	case func(func(), func()):
		return func(args []Slot, call callbackInvoker, _ []Slot) { fn(call.void(args[0]), call.void(args[1])) }
	}
	// Resolve mixed and larger signatures once. Each invocation captures
	// individual closures before the VM can grow or reuse its registers.
	host := reflect.ValueOf(v)
	if host.Kind() != reflect.Func {
		return nil
	}
	t := host.Type()
	if t.NumIn() < 2 || t.NumOut() != 0 || t.IsVariadic() {
		return nil
	}
	bind := make([]func(callbackInvoker, Slot) reflect.Value, t.NumIn())
	for j := range bind {
		switch t.In(j) {
		case reflect.TypeFor[func()]():
			bind[j] = func(call callbackInvoker, v Slot) reflect.Value { return reflect.ValueOf(call.void(v)) }
		case reflect.TypeFor[func() any]():
			bind[j] = func(call callbackInvoker, v Slot) reflect.Value { return reflect.ValueOf(call.factory(v)) }
		case reflect.TypeFor[func(int) int]():
			bind[j] = func(call callbackInvoker, v Slot) reflect.Value { return reflect.ValueOf(call.unary(v)) }
		default:
			return nil
		}
	}
	return func(args []Slot, call callbackInvoker, _ []Slot) {
		in := make([]reflect.Value, len(bind))
		for j, wrap := range bind {
			in[j] = wrap(call, args[j])
		}
		host.Call(in)
	}
}

func staticCallback(p *hostLayout, fn HostInvoker, async bool) callbackFunc {
	site := hostSite(p, EffectUnknown)
	site.Second = 1
	return func(args []Slot, invoke callbackInvoker, results []Slot) {
		state := &hostReentry{invoke: invoke, results: results, async: async}
		frame := CallFrame{args, site, p, state}
		for next := fn; next != nil; {
			next(frame)
			if !state.pending {
				return
			}
			invoke.call(nil, []Slot{{X: state.wait}})
			next = state.resume()
		}
	}
}

// Callback wrappers resume after a script call at the first jump. An
// asynchronous host can instead wait on an ordinary channel receive.
// Keep that channel separate from both the results and the parked host.
const callbackWaitPC = 2

func (call *CallbackHost) returnPC() int {
	if call.async {
		return callbackWaitPC + 2
	}
	return callbackWaitPC
}

func (call *CallbackHost) body(session Reg) []Instruction {
	index := session + 1 + Reg(call.layout.Exchange)
	if call.async {
		index++
	}
	code := []Instruction{{Op: OpHostCallback, D: index, A: session}, {Op: vm.Jump}}
	if call.async {
		code = append(code, Instruction{Op: OpChanRecv, D: index - 1, A: index - 1, B: Reg(ReferenceKind)}, Instruction{Op: vm.Jump})
	}
	if len(call.layout.Out) != 0 {
		code = append(code, Instruction{Op: OpReturn, D: session + 1})
	}
	return code
}

func (f *Function) CallbackBody(pos token.Pos, call *CallbackHost) {
	f.Code = call.body(Reg(len(f.Params)))
	index := f.Code[0].D
	f.Size = int(index) + 1
	f.Literals = []Literal{{Index: index, Val: Slot{X: call}}}
	f.finishWrapper(pos)
}

// Wrappers have no locals or defers. A recovered panic returns zero values.
func (f *Function) finishWrapper(pos token.Pos) {
	f.Code = append(f.Code, Instruction{Op: OpReturn}, Instruction{Op: OpUnwind, D: Reg(len(f.Code))})
	f.Locations = make([]token.Pos, len(f.Code))
	for j := range f.Locations {
		f.Locations[j] = pos
	}
}

type callbackSession struct {
	next    func() (callbackRequest, bool)
	stop    func()
	one     [1]Slot
	results []Slot // host output, preserved across all script calls
	reply   []Slot // callback output, borrowed only while the host runs
	failure any
	origins map[reflect.Value]*scriptPanic
}

type cancelCallback struct{}

// A host defer can invoke more callbacks before the original panic escapes.
// Keep their origins until the host returns. Interface values themselves
// may be uncomparable, or distinct slices with identical contents.
func (s *callbackSession) fail(p *scriptPanic) {
	if s.origins == nil {
		s.origins = make(map[reflect.Value]*scriptPanic)
	}
	v := p.value
	if v == nil {
		// Give each zero-sized PanicNilError a distinct address.
		var payload struct {
			runtime.PanicNilError
			_ byte
		}
		v = &payload.PanicNilError
	}
	s.origins[reflect.ValueOf(v)] = p
	s.failure = v
}

func parkHost(i *Instance, args []Slot, host *CallbackHost) *callbackSession {
	s := new(callbackSession)
	if n := len(host.layout.Out); n <= len(s.one) {
		s.results = s.one[:n]
	} else {
		s.results = make([]Slot, n)
	}
	s.next, s.stop = iter.Pull(func(yield func(callbackRequest) bool) {
		active := true
		defer func() {
			args = nil
			active = false
			if v := recover(); v != nil && v != (cancelCallback{}) {
				panic(v)
			}
		}()
		invoke := func(cl *Closure, arg []Slot) []Slot {
			if !active {
				return i.callRetained(cl, arg)
			}
			// Between async stages, a saved callback is a retained call.
			// Reentering this parked iterator would resume it twice.
			active = cl != nil
			if !yield(callbackRequest{cl, arg}) {
				panic(cancelCallback{})
			}
			active = true
			if v := s.failure; v != nil {
				s.failure = nil
				panic(v)
			}
			return s.reply
		}
		host.run(args, callbackInvoker{i, invoke}, s.results)
	})
	return s
}

// Reentry may move the VM stack. Borrow the current reply only until the
// host yields again, and never overwrite values it has already returned.
func (s *callbackSession) resume(reply []Slot) (req callbackRequest, more bool) {
	s.reply = reply
	defer func() {
		s.reply = nil
		if more || s.origins == nil {
			return
		}
		// Restore the script fault only on the VM side of iter.Pull.
		// A retained callback must not keep the fault chain alive.
		origins := s.origins
		s.origins = nil
		if v := recover(); v != nil {
			if p := origins[reflect.ValueOf(v)]; p != nil {
				panic(p)
			}
			panic(v)
		}
	}()
	return s.next()
}

// No script callback can reenter the VM when all callback arguments are
// nil. The adapter can write directly into its caller's result window.
func (h *CallbackHost) canRunDirect(args []Slot) bool {
	for j := range h.layout.Callbacks {
		if callbackTarget(args[j]) != nil {
			return false
		}
	}
	return true
}

func (h *CallbackHost) runDirect(i *Instance, r []Slot, session Reg) int {
	if h.direct == nil {
		h.run(r[:session], callbackInvoker{instance: i}, r[session+1:session+1+Reg(len(h.layout.Out))])
		return h.returnPC()
	}
	next := h.direct
	var state *hostReentry
	if h.async {
		if s, _ := r[session].X.(*hostReentry); s != nil {
			state = s
			next = state.resume()
		} else {
			state = &hostReentry{async: true}
			r[session].X = state
		}
	}
	if next != nil {
		site := hostSite(h.layout, EffectUnknown).at(session+1, 0, 1)
		next(CallFrame{r, site, h.layout, state})
	}
	if state != nil && state.pending {
		r[len(r)-2] = Slot{X: state.wait}
		return callbackWaitPC
	}
	return h.returnPC()
}

// A zero PC means the callback has entered a script frame.
func (f *Func) runCallback(r []Slot, host *CallbackHost, session Reg, pc int) int {
	s, _ := r[session].X.(*callbackSession)
	if s == nil {
		top := &f.state.Frames[len(f.state.Frames)-1]
		if top.Fn.scopeExits != nil && top.Fn.canSkipScope(f, &r[0], len(f.state.Frames), top.childBase()) {
			return host.returnPC()
		}
		if host.Method != nil {
			r[0] = Slot{X: host.Method.bindMethodCallback(f.state.Instance, r[0])}
		}
		if host.canRunDirect(r[:session]) {
			return host.runDirect(f.state.Instance, r, session)
		}
		s = parkHost(f.state.Instance, r[:session], host)
		r[session].X = s
	}
	req, more := s.resume(r[session+1:])
	if !more {
		copy(r[session+1:], s.results)
		clear(s.results)
		return host.returnPC()
	}
	if req.target == nil {
		r[len(r)-2] = req.args[0]
		return callbackWaitPC
	}
	cl := req.target
	f.enter(cl.Fn, cl, req.args, session+1, pc)
	return 0
}

// A retained callback starts a separate, bounded invocation.
func (i *Instance) callRetained(cl *Closure, slots []Slot) []Slot {
	f := i.closureFunc(cl)
	if i.callbackBudget > 0 {
		f.Budget = i.callbackBudget
	}
	// Both adapters already supplied checked VM slots, including the
	// variadic tail. A script pointer is not a public HostPointer value.
	if f.state.Words != nil {
		for j := range slots {
			f.state.Words[j] = packWord(&slots[j])
		}
	} else {
		copy(f.state.Regs, slots)
	}
	f.pushEntry()
	value, err := f.Resume()
	values := f.finishGo(value, err, retainedCallback).Results()
	out := make([]Slot, len(values))
	for j, v := range values {
		out[j] = v.plainSlot()
	}
	return out
}

// The script may itself be waiting inside a host callback. Release that
// parked host on refusal, panic or Goexit, before returning to the caller.
func (f *Func) yieldCallback() {
	granted := false
	defer func() {
		if !granted {
			f.Cancel()
		}
	}()
	granted = f.state.Instance.callbackYield()
	if !granted {
		panic(ErrBudget)
	}
}

func (i *Instance) closureFunc(cl *Closure) *Func {
	f := NewFunc(i, cl.Fn)
	f.state.env = cl
	return f
}

// A closure exposed by a debugger has no host callback scheduler.
func (i *Instance) callClosure(cl *Closure, args []Value) Value {
	return i.closureFunc(cl).callFromGo(args, debugClosure)
}

// Unwind and cancellation must address the same session as opHostCallback.
func (fr *Frame) callbackCell(regs []Slot) *Slot {
	return &regs[fr.Base+int(fr.Fn.Code[0].A)]
}

func (fr *Frame) takeCallbackStop(regs []Slot) func() {
	if fr.Fn.Code[0].Op == OpHostCallback {
		cell := fr.callbackCell(regs)
		if cb, ok := cell.X.(*callbackSession); ok {
			cell.X = nil
			cb.failure, cb.origins = nil, nil
			return cb.stop
		}
	}
	return nil
}

// GoFunc shares captures and globals but owns its stack and survives Release.
// It inherits the current budget. A suspension cancels the call and panics
// with the suspension error. Script panics carry *PanicError.
// Native maps and channels keep their identity. Arrays pass by value.
func (f *Func) GoFunc() (any, error) {
	if f == nil || f.state.Entry == nil {
		return nil, ErrReleased
	}
	t, err := f.state.Entry.goSignature()
	if err != nil {
		return nil, err
	}
	fn := f.forkGo()
	switch t {
	case reflect.TypeFor[func()]():
		return func() { fn.invokeGo(nil) }, nil
	case reflect.TypeFor[func() int]():
		return func() int { return fn.invokeGo(nil).slot.I }, nil
	case reflect.TypeFor[func() bool]():
		return func() bool { return fn.invokeGo(nil).slot.B }, nil
	case reflect.TypeFor[func(int)]():
		return func(n int) { fn.invokeGo([]Value{Int(n)}) }, nil
	case reflect.TypeFor[func(int) int]():
		return func(n int) int { return fn.invokeGo([]Value{Int(n)}).slot.I }, nil
	case reflect.TypeFor[func(int) bool]():
		return func(n int) bool { return fn.invokeGo([]Value{Int(n)}).slot.B }, nil
	}
	return f.state.Entry.reflectFunc(t, fn.invokeGo), nil
}

func (f *Func) forkGo() *Func {
	g := NewFunc(f.state.Instance, f.state.Entry)
	g.state.env, g.Budget, g.PropagateHostPanics = f.state.env, f.Budget, true
	return g
}

func (f *Func) invokeGo(args []Value) Value {
	// The host may synchronously reenter its own exported closure.
	if f.running.Load() {
		f = f.forkGo()
	}
	return f.callFromGo(args, goExport)
}

type goEntry uint8

const (
	goExport goEntry = iota
	debugClosure
	retainedCallback
)

func (f *Func) callFromGo(args []Value, entry goEntry) Value {
	v, err := f.Call(args...)
	return f.finishGo(v, err, entry)
}

// Only a detached host callback may ask the scheduler for another slice.
// A GoFunc entry reports script panics as PanicError. The two closure
// entries relay the original panic payload to the host.
func (f *Func) finishGo(v Value, err error, entry goEntry) Value {
	for err == ErrBudget && entry == retainedCallback && f.state.Instance.callbackYield != nil {
		f.yieldCallback()
		v, err = f.Resume()
	}
	if err != nil {
		if err != ErrBusy {
			f.Cancel()
		}
		if fault, ok := err.(*PanicError); ok && entry != goExport {
			panic(nonNilPanic(fault.Value))
		}
		panic(err)
	}
	return v
}

func (fn *Function) goSignature() (reflect.Type, error) {
	if len(fn.Params)+len(fn.Results) > 128 {
		return nil, fmt.Errorf("%s: function too large for reflect.FuncOf", fn.Name)
	}
	in := make([]reflect.Type, len(fn.Params))
	out := make([]reflect.Type, len(fn.Results))
	for j, k := range fn.Params {
		in[j] = fn.Input(j).goType()
		if in[j] == nil {
			in[j] = k.NativeType()
		}
		if in[j] == nil {
			return nil, fmt.Errorf("%s: unsupported Go function type %s", fn.Name, k)
		}
	}
	for j, k := range fn.Results {
		out[j] = k.NativeType()
		if out[j] == nil {
			return nil, fmt.Errorf("%s: unsupported Go function type %s", fn.Name, k)
		}
		if exports := fn.Module.code.Exports; exports != nil {
			if b := exports.Results[ResultSite{fn, j}]; b != nil {
				out[j] = b.Typ
			}
		}
	}
	return reflect.FuncOf(in, out, fn.Variadic), nil
}

func reflectedArgument(v reflect.Value, k Kind) Value {
	switch k {
	case PointerKind:
		return pointerArgument(v.Interface())
	case InterfaceKind:
		return Any(v.Interface())
	case Structure:
		return Value{recordSnapshot(v), k}
	}
	return Value{nativeSlot(v, k), k}
}

func (fn *Function) reflectFunc(t reflect.Type, call func([]Value) Value) any {
	return reflect.MakeFunc(t, func(in []reflect.Value) []reflect.Value {
		args := make([]Value, len(in))
		for j, v := range in {
			args[j] = reflectedArgument(v, fn.Params[j])
		}
		results := call(args).Results()
		out := make([]reflect.Value, len(results))
		for j, v := range results {
			out[j] = v.reflectValue(t.Out(j))
		}
		return out
	}).Interface()
}

func (p *Program) callbackID(t reflect.Type) int {
	return p.code.CallbackIDs[NativeSignature(t, true)]
}

// Make a private wrapper once per binding. Normal indirect calls, panic
// unwinding and reentry then share the caller's stack and instruction budget.
// Nothing in the compiled program retains the host closure.
func (i *Instance) bindNativeCallback(fn any) (Value, error) {
	h, err := BindNative("callback", fn)
	if err != nil || !h.CanWrap() {
		return Value{}, fmt.Errorf("unsupported host callback %T", fn)
	}
	id := i.program.callbackID(h.Native)
	if id == 0 {
		return Value{}, fmt.Errorf("no script callback parameter matching %T", fn)
	}
	f := i.program.nativeFrame("callback", h.Native, id)
	if h.Callback != nil {
		for j, nested := range h.Callback.layout.Callbacks {
			param := i.program.callbackID(nested.Type)
			if param == 0 {
				return Value{}, fmt.Errorf("missing callback signature for parameter %d of %T", j+1, fn)
			}
			f.BindInput(j, ParamBinding{Callback: param})
		}
		f.CallbackBody(0, h.Callback)
	} else {
		f.nativeBody(h)
	}
	return i.expose(Slot{X: &Closure{Fn: f}}, Callable)
}

func (p *Program) nativeFrame(name string, t reflect.Type, id int) *Function {
	f := &Function{Module: p, Name: name}
	f.Qualified, f.SignatureID, f.Variadic = name, id, t.IsVariadic()
	f.Params, f.Results = make([]Kind, t.NumIn()), make([]Kind, t.NumOut())
	for j := range f.Params {
		arg := t.In(j)
		f.Params[j] = hostKind(arg)
		switch f.Params[j] {
		case PointerKind:
			if arg.Elem().PkgPath() == "" {
				f.BindInput(j, ParamBinding{Pointer: arg})
			}
		case InterfaceKind:
			if s := streamFor(arg); s != nil {
				f.BindInput(j, ParamBinding{Stream: s})
			}
		}
	}
	for j := range f.Results {
		f.Results[j] = hostKind(t.Out(j))
	}
	return f
}

func (f *Function) nativeBody(h Host) {
	dst := Reg(len(f.Params))
	f.HostWrap = true
	f.Size = max(1, len(f.Params)+len(f.Results))
	f.Calls = []NativeCall{{Invoke: h.Call}}
	if len(f.Params) == 2 {
		f.Calls[0].Y = 1
	}
	f.Code = []Instruction{{Op: vm.Host, D: dst}}
	p := f.Module
	for j, k := range f.Results {
		if k != Callable {
			continue
		}
		// Only factories need a private function table for opClosure.
		if f.Module == p {
			f.Module = newProgram(Code{Files: p.code.Files, Funcs: []*Function{f}})
		}
		nested := h.Binding.layout.Functions[j]
		child := f.Module.nativeFrame("<host.result>", nested.Type, p.callbackID(nested.Type))
		child.ID = Reg(len(f.Module.code.Funcs))
		f.Module.code.Funcs = append(f.Module.code.Funcs, child)
		child.TableBody(0)
		code := child.CaptureResult(Reg(len(f.Code)), dst+Reg(j), Reg(f.Size))
		f.Code = append(f.Code, code[:]...)
		f.Size++
	}
	f.Code = append(f.Code, Instruction{Op: OpReturn, D: dst})
	f.finishWrapper(0)
}

type MethodCallback struct {
	Name   string
	Invoke func(func())
}

// Both compilation and bytecode reload bind the actual implementation.
// The method name identifies the script wrapper that supplies its callback.
func BindOverride(name string, value any) (Host, string, error) {
	method, ok := value.(MethodCallback)
	if ok {
		if !token.IsIdentifier(method.Name) || !token.IsExported(method.Name) {
			return Host{}, "", fmt.Errorf("%s: expected exported method name, got %q", name, method.Name)
		}
		value = method.Invoke
	}
	h, err := BindNative(name, value)
	return h, method.Name, err
}

// The wrapper's method site is the single source of the method key.
// Only an invocation can capture the current instance's receiver.
func (f *Function) bindMethodCallback(i *Instance, x Slot) *Closure {
	key := f.Literals[0].Val.X.(MethodSite).Key
	v := i.checkedBox(x.X)
	if v == nil || v.currentType().Methods[key].Body == nil {
		return nil
	}
	return &Closure{Fn: f, cells: []*Slot{&x}}
}
