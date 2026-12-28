package engine

import (
	"fmt"
	"reflect"
	"slices"

	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/vm"
)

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
		return func() {
			target := fn.goTarget()
			target.checkGo(target.callVoid())
		}, nil
	case reflect.TypeFor[func() int]():
		return func() int { return fn.invokeGo(nil).slot.I }, nil
	case reflect.TypeFor[func() bool]():
		return func() bool { return fn.invokeGo(nil).slot.Bool() }, nil
	case reflect.TypeFor[func(int)]():
		return func(n int) { fn.invokeGo([]Value{Int(n)}) }, nil
	case reflect.TypeFor[func(float64) float64]():
		return func(n float64) float64 { return fn.invokeGo([]Value{Float(n)}).slot.Float() }, nil
	case reflect.TypeFor[func(int) int]():
		return func(n int) int { return fn.invokeGo([]Value{Int(n)}).slot.I }, nil
	case reflect.TypeFor[func(int) bool]():
		return func(n int) bool { return fn.invokeGo([]Value{Int(n)}).slot.Bool() }, nil
	}
	return f.state.Entry.reflectFunc(t, fn.invokeGo), nil
}

func (f *Func) forkGo() *Func {
	g := NewFunc(f.state.Instance, f.state.Entry)
	g.state.env, g.Budget, g.PropagateHostPanics = f.state.env, f.Budget, true
	return g
}

// The host may synchronously reenter its own exported closure.
func (f *Func) goTarget() *Func {
	if f.running.Load() {
		return f.forkGo()
	}
	return f
}

func (f *Func) invokeGo(args []Value) Value {
	f = f.goTarget()
	v, err := f.Call(args...)
	f.checkGo(err)
	return v
}

func (f *Func) checkGo(err error) {
	if err != nil {
		f.cancelGo(err)
		panic(err)
	}
}

// The func() adapter has no arguments to prepare or result to export.
// End the invocation before checkGo cancels a suspended call.
func (f *Func) callVoid() error {
	if err := f.begin(); err != nil {
		return err
	}
	defer f.end()
	if f.suspended() {
		return ErrBusy
	}
	f.pushEntry()
	return f.run(nil, nil, &Value{})
}

// A host defer can invoke a callback while cancellation is stopping the host.
// Return zero values of the declared types without starting another invocation.
func (cl *Closure) stoppedResults() []Slot {
	if cl == nil { // An async wait cannot start another phase during cleanup.
		panic(cancelCallback{})
	}
	out := make([]Slot, len(cl.Fn.Results))
	// Native record conversion starts with a zero struct, so an empty
	// field list suffices. Arrays still require correctly sized storage.
	for j, k := range cl.Fn.Results {
		out[j] = k.ZeroSlot(&RecordShape{})
	}
	return out
}

// Retained closures and class methods start separate, bounded invocations.
func (i *Instance) runCallback(entry *Function, env *Closure, slots []Slot) Value {
	f := i.takeCallback(entry, env)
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
	// Only a detached host callback may ask the scheduler for another slice.
	for err == ErrBudget && i.callbackYield != nil {
		f.yieldCallback()
		value, err = f.Resume()
	}
	if err != nil {
		f.panicClosure(err)
	}
	i.putCallback(f)
	return value
}

func (i *Instance) callRetained(cl *Closure, slots []Slot) []Slot {
	values := i.runCallback(cl.Fn, cl, slots).Results()
	// The adapter's private argument slots are free after the entry copy.
	n := len(values)
	if n > cap(slots) {
		slots = make([]Slot, n)
	}
	slots = slots[:n:n]
	for j, v := range values {
		slots[j] = v.plainSlot()
	}
	return slots
}

// A word stack cannot run a tagged callback and vice versa.
func (i *Instance) idleCallback(words bool) **Func {
	if words {
		return &i.idleWordCall
	}
	return &i.idleSlotCall
}

// Idle handles own only cleared storage. Remove a handle from circulation
// before the script can reenter and reinstall literals for the new entry.
func (i *Instance) takeCallback(entry *Function, env *Closure) *Func {
	idle := i.idleCallback(entry.Scalar)
	f := *idle
	if f == nil || !entry.Scalar && entry.Size > cap(f.state.Regs) {
		f = NewFunc(i, entry)
	} else {
		*idle = nil
		f.state.bind(i, entry)
		if entry.Scalar {
			f.initWords(entry, 0)
		} else {
			f.state.Regs = f.state.Regs[:entry.Size]
		}
	}
	f.state.env = env
	return f
}

// Keep one small stack per layout. Drop captured cells, task state and
// scratch buffers. Panics bypass this path entirely.
func (i *Instance) putCallback(f *Func) {
	s := &f.state
	if i.interrupt.Stopped() || f.suspended() || cap(s.Frames) > initialFrameCapacity ||
		max(cap(s.Regs), cap(s.Words)) > smallStackSlots {
		return
	}
	clear(s.Frames[:cap(s.Frames)])
	clear(s.Regs[:cap(s.Regs)])
	clear(s.Words[:cap(s.Words)])
	f.Budget = i.config.Budget
	*s = funcState{
		Words:     s.Words,
		callStack: callStack{Frames: s.Frames, Regs: s.Regs},
	}
	*i.idleCallback(s.Words != nil) = f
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
	if stats := f.state.Instance.stats; stats != nil {
		stats.CallbackYields++
		defer stats.end(stats.mark(), &stats.CallbackYieldTime)
	}
	granted = f.state.Instance.callbackYield()
	if !granted {
		panic(ErrBudget)
	}
}

// A closure exposed by a debugger has no host callback scheduler.
func (i *Instance) callClosure(cl *Closure, args []Value) Value {
	f := NewFunc(i, cl.Fn)
	f.state.env = cl
	v, err := f.Call(args...)
	if err != nil {
		f.panicClosure(err)
	}
	return v
}

// An overlapping invocation owns its continuation.
func (f *Func) cancelGo(err error) {
	if err != ErrBusy {
		f.Cancel()
	}
}

// Closure callbacks relay the original panic payload. GoFunc preserves
// the PanicError with its source position and frame history.
func (f *Func) panicClosure(err error) {
	f.cancelGo(err)
	if fault, ok := err.(*PanicError); ok {
		panic(nonNilPanic(fault.Value))
	}
	panic(err)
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
	return p.code.CallbackIDs[NativeSignature(t, hostabi.CallbackKey)]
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
	f := &Function{Module: p, Name: name, nativeCallback: true}
	f.Qualified, f.SignatureID, f.Variadic = name, id, t.IsVariadic()
	f.Params, f.Results = make([]Kind, t.NumIn()), make([]Kind, t.NumOut())
	for j := range f.Params {
		arg := t.In(j)
		f.Params[j] = hostKind(arg)
		switch f.Params[j] {
		case PointerKind:
			switch {
			case arg == reflect.TypeFor[*any]():
				f.BindInput(j, ParamBinding{Pointer: AnyKind})
			case hostabi.IsVariable(arg):
				f.BindInput(j, ParamBinding{Pointer: hostScalar(arg.Elem())})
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
	f.Calls = []NativeCall{{Invoke: h.Call, CheckResults: slices.Contains(f.Results, AnyKind)}}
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
		nested := h.Native.Out(j)
		child := f.Module.nativeFrame("<host.result>", nested, p.callbackID(nested))
		child.ID = Reg(len(f.Module.code.Funcs))
		f.Module.code.Funcs = append(f.Module.code.Funcs, child)
		child.TableBody(0)
		code := child.CaptureCallable(Reg(len(f.Code)), dst+Reg(j), Reg(f.Size))
		f.Code = append(f.Code, code[:]...)
		f.Size++
	}
	f.Code = append(f.Code, Instruction{Op: OpReturn, D: dst})
	f.finishWrapper(0)
}
