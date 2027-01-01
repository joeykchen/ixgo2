package engine

import (
	"fmt"
	"go/token"
	"iter"
	"reflect"
	"runtime"

	"github.com/joeykchen/ixgo2/internal/engine/trace"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Callback hosts are parked whenever they reenter the script. The script
// runs on the original VM stack with its remaining instruction budget.
// A direct call needs no environment. A zero request waits on a channel.
type callbackRequest struct {
	fn  *Function
	env *Closure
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
	return invoke.action(callbackTarget(v))
}

func (invoke callbackInvoker) action(target *Closure) func() {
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

type callbackFunc func([]Slot, callbackInvoker, []Slot)
type CallbackHost struct {
	Origin      HostOrigin
	run         callbackFunc
	direct      HostInvoker
	withContext func(any, CallFrame)
	layout      *hostLayout
	Method      *Function
	site        HostCallSite // arguments, session, then results
	async       bool
	reenter     bool // Reentry via linked methods, independently of callback arguments.
	once        Reg  // one-based argument index when called synchronously at most once
}

// Supply space for a scalar reply even when there are no arguments.
// A retained call reuses it after the original session has ended.
func scalarCallback[T any](invoke callbackInvoker, cl *Closure, get func(Slot) T) func() T {
	if cl == nil {
		return nil
	}
	var reply [1]Slot
	return func() T { return get(invoke.call(cl, reply[:0])[0]) }
}

func resultCallback[T any](fn func(func() T) T, get func(Slot) T, put func(T) Slot) callbackFunc {
	return func(args []Slot, invoke callbackInvoker, result []Slot) {
		result[0] = put(fn(scalarCallback(invoke, callbackTarget(args[0]), get)))
	}
}

func callbackAdapter(v any) callbackFunc {
	switch fn := v.(type) {
	case func(func() bool) bool:
		return resultCallback(fn, Slot.Bool, vm.Boolean)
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
	case func(func() any, []any):
		return func(args []Slot, call callbackInvoker, _ []Slot) { fn(call.factory(args[0]), sliceOf[any](args[1].X)) }
	case func(func(), func()):
		return func(args []Slot, call callbackInvoker, _ []Slot) { fn(call.void(args[0]), call.void(args[1])) }
	case func(func(), func(int) int):
		return func(args []Slot, call callbackInvoker, _ []Slot) { fn(call.void(args[0]), call.unary(args[1])) }
	case func(func(), func() any):
		return func(args []Slot, call callbackInvoker, _ []Slot) { fn(call.void(args[0]), call.factory(args[1])) }
	}
	return nil
}

// Only the initial invocation receives Host. Resumption uses the
// continuation supplied to Suspend, without replaying the adapter.
func (h *CallbackHost) entry(i *Instance, fn HostInvoker) HostInvoker {
	if h.withContext == nil {
		return fn
	}
	return func(f CallFrame) { h.withContext(i.hostContext(), f) }
}

func (h *CallbackHost) staticCallback(fn HostInvoker) callbackFunc {
	return func(args []Slot, invoke callbackInvoker, results []Slot) {
		state := &hostReentry{invoke: invoke, results: results, async: h.async}
		frame := CallFrame{regs: args, site: h.site.at(0, 0, 1), layout: h.layout, callback: state, instance: invoke.instance}
		for next := h.entry(invoke.instance, fn); next != nil; {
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

func (f *Function) callbackWrapper() bool {
	return len(f.Code) > 0 && f.Code[0].Op == OpHostCallback
}

// Read the callback literal only after linking.
func (f *Function) callbackHost() *CallbackHost {
	if !f.callbackWrapper() {
		return nil
	}
	return f.Literals[0].Val.X.(*CallbackHost)
}

func (f *Function) mayReenter() bool {
	h := f.callbackHost()
	return h != nil && !h.contextOnly()
}

// A synchronous contextual adapter can use the callback instruction just
// to obtain the current instance, without any script callback.
func (h *CallbackHost) contextOnly() bool {
	return h != nil && h.withContext != nil && !h.async && h.Method == nil && len(h.layout.Callbacks) == 0
}

func (h *CallbackHost) invokeContext(i *Instance, r []Slot) {
	h.withContext(i.hostContext(), CallFrame{regs: r, site: h.site, layout: h.layout, instance: i})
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

type callbackPhase uint8

const (
	callbackActive   callbackPhase = iota // includes a synchronous script call
	callbackWaiting                       // asynchronous wait, no synchronous caller
	callbackStopping                      // unwinding the parked host
	callbackReturned                      // saved callbacks are now independent
)

type callbackSession struct {
	yield    func(callbackRequest) bool
	activity *trace.Activity
	plain    bool // native instructions resume at their own PC
	phase    callbackPhase

	next    func() (callbackRequest, bool)
	stop    func()
	one     [1]Slot
	results []Slot // host output, preserved across all script calls
	slots   []Slot // host arguments or reply on resume, callback arguments on yield
	failure any
	origins map[reflect.Value]*scriptPanic
}

// pullHost hands execution back and forth between the VM and one host.
// A native iter.Pull cannot switch OS threads or lock depth when a parked
// host resumes. Wasm has no thread switches and can use the cheaper iterator.
func pullHost(run iter.Seq[callbackRequest]) (func() (callbackRequest, bool), func()) {
	if runtime.GOARCH == "wasm" {
		return iter.Pull(run)
	}

	// Each send hands exclusive access to the other side. A parked host
	// receives a final turn on cancellation so it can unwind before closing
	// the channel. Only the VM can stop a host, and only while it is parked.
	var state struct {
		failure           any
		returned, stopped bool
		start             func()
	}
	turn := make(chan callbackRequest)
	state.start = func() {
		defer func() {
			state.failure = recover()
			close(turn)
		}()
		run(func(r callbackRequest) bool {
			if !state.stopped {
				turn <- r
				<-turn
			}
			return !state.stopped
		})
		state.returned = true
	}

	next := func() (callbackRequest, bool) {
		if start := state.start; start != nil {
			state.start = nil
			go start()
		} else {
			turn <- callbackRequest{}
		}
		if r, more := <-turn; more {
			return r, true
		}
		if state.failure != nil {
			panic(state.failure)
		}
		if !state.returned {
			runtime.Goexit()
		}
		return callbackRequest{}, false
	}
	return next, func() {
		state.stopped = true
		next()
	}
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

func parkHost(i *Instance, activity *trace.Activity, args []Slot, host *CallbackHost) *callbackSession {
	s := &callbackSession{slots: args}
	if n := len(host.layout.Out); n <= len(s.one) {
		s.results = s.one[:n]
	} else {
		s.results = make([]Slot, n)
	}
	s.start(i, activity, host.run)
	return s
}

// A saved callback belongs to its registering session, but only the
// innermost running host can yield to the VM. An async wait or a completed
// registration instead starts a separate retained call.
func (s *callbackSession) start(i *Instance, activity *trace.Activity, run callbackFunc) {
	s.activity = activity
	s.next, s.stop = pullHost(func(yield func(callbackRequest) bool) {
		s.yield = yield
		s.activity.SetHost(true)
		defer func() {
			s.activity.SetHost(false)
			// Retained callbacks no longer need the host stack or its panic.
			s.phase = callbackReturned
			s.activity, s.yield, s.next, s.stop = nil, nil, nil, nil
			if v := recover(); v != nil && v != (cancelCallback{}) {
				panic(v)
			}
		}()
		invoke := callbackInvoker{i, func(cl *Closure, args []Slot) []Slot {
			if s.phase == callbackStopping || i.stoppingHost() {
				return cl.stoppedResults()
			}
			if s.phase == callbackActive && i.hostSession != nil {
				return i.hostSession.request(callbackRequest{env: cl}, args)
			}
			return i.callRetained(cl, args)
		}}
		run(s.slots, invoke, s.results)
	})
}

func (s *callbackSession) request(req callbackRequest, args []Slot) []Slot {
	if req.env != nil {
		req.fn = req.env.Fn
	} else if req.fn == nil {
		s.phase = callbackWaiting
	}
	s.activity.SetHost(false)
	s.slots = args
	if !s.yield(req) {
		panic(cancelCallback{})
	}
	s.activity.SetHost(true)
	s.phase = callbackActive
	if v := s.failure; v != nil {
		s.failure = nil
		panic(v)
	}
	return s.slots
}

// Reentry may move the VM stack. Take the callback arguments by value
// and release the borrowed slice before the VM runs again.
func (s *callbackSession) resume(f *Func, top *Frame) (req callbackRequest, args []Slot, more bool) {
	i := f.state.Instance
	// An escaping panic must not route subsequent script defers into a
	// completed host. Only a parked call belongs to the parent frame.
	f.takeHost(top)
	outer := i.hostSession
	i.hostSession = s
	defer func() {
		i.hostSession = outer
		s.slots = nil
		if more {
			top.host = s
			f.countHost(s, 1)
			return
		}
		if s.origins == nil {
			return
		}
		// Restore the script fault only after control returns to the VM.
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
	req, more = s.next()
	return req, s.slots, more
}

// No script callback can reenter the VM when all callback arguments are
// nil. The adapter can write directly into its caller's result window.
func (h *CallbackHost) canRunDirect(args []Slot) bool {
	if h.reenter {
		return false
	}
	for j := range h.layout.Callbacks {
		if callbackTarget(args[j]) != nil {
			return false
		}
	}
	return true
}

func (h *CallbackHost) runDirect(i *Instance, r []Slot, session Reg) int {
	next := h.entry(i, h.direct)
	if next == nil {
		h.run(r[:session], callbackInvoker{instance: i}, r[session+1:session+1+Reg(len(h.layout.Out))])
		return h.returnPC()
	}
	var state *hostReentry
	if h.async {
		if s, _ := r[session].X.(*hostReentry); s != nil {
			state = s
			next = state.resume()
		} else {
			state = &hostReentry{async: true}
			r[session] = Slot{X: state}
		}
	}
	if next != nil {
		next(CallFrame{regs: r, site: h.site, layout: h.layout, callback: state, instance: i})
	}
	if state != nil && state.pending {
		r[len(r)-2] = Slot{X: state.wait}
		return callbackWaitPC
	}
	return h.returnPC()
}

// Decide before entering the host. Once native code has started it must
// never be restarted, even if it returns without invoking its callback.
func (h *CallbackHost) inlineCallback(f *Func, r []Slot, session Reg, left *int, poll vm.Poll) (started bool) {
	cl := callbackTarget(r[h.once-1])
	if cl == nil || cl.Fn.Size > len(hostScratch{}.window) ||
		!f.canElideCalls() || f.state.framesLeft() <= 0 ||
		f.state.top().childBase()+cl.Fn.Size > MaxSlots {
		return false
	}
	n := cl.scalarCost()
	if n == 0 || n+2 > *left {
		return false
	}
	i := f.state.Instance
	called, stopped := false, false
	defer func() {
		if called {
			*left -= n + 2 // callback, jump and host continuation
		}
		called = true // invalidate even when the host did not call it
		if stopped {
			if v := recover(); v != nil && v != (cancelCallback{}) {
				panic(v)
			}
		}
	}()
	invoke := callbackInvoker{i, func(target *Closure, args []Slot) []Slot {
		if called || target != cl {
			panic("ixgo2: EffectCallbackOnce contract violated")
		}
		if poll.Stopped() {
			stopped = true
			panic(cancelCallback{})
		}
		called = true
		reply := r[session : session+Reg(len(cl.Fn.Results))]
		cl.runBlock(f.scratch().window[:cl.Fn.Size], args, reply)
		return reply
	}}
	started = true // cancellation unwinds the host without replaying it
	h.run(r[:session], invoke, r[session+1:session+1+Reg(len(h.layout.Out))])
	return true
}

// A zero PC means the callback has entered a script frame.
func (f *Func) runCallback(r []Slot, host *CallbackHost, session Reg, pc int, left *int, poll *vm.Poll) int {
	top := f.state.top()
	s := top.host
	if s == nil {
		if top.Fn.scopeExits != nil && top.Fn.canSkipScope(f, &r[0], f.state.framesLeft(), top.childBase()) {
			return host.returnPC()
		}
		if host.Method != nil {
			r[0] = Slot{X: host.Method.bindMethodCallback(f.state.Instance, r[0])}
		}
		if !f.inCallback() {
			if host.contextOnly() {
				host.invokeContext(f.state.Instance, r)
				return host.returnPC()
			}
			if host.once != 0 && host.inlineCallback(f, r, session, left, *poll) {
				return host.returnPC()
			}
			if host.canRunDirect(r[:session]) {
				return host.runDirect(f.state.Instance, r, session)
			}
		}
		s = parkHost(f.state.Instance, f.state.activity, r[:session], host)
	}
	req, args, more := s.resume(f, top)
	if !more {
		copy(r[session+1:], s.results)
		clear(s.results)
		return host.returnPC()
	}
	if s.phase == callbackWaiting {
		r[len(r)-2] = args[0]
		return callbackWaitPC
	}
	f.enter(req.fn, req.env, args, 0, pc)
	return 0
}

// A plain host can fire an event supplied to an outer host that is
// already waiting for script code. Suspend the innermost host instead.
// The original register slice may move while the callback is running.
func (f *Func) nestedHost(top *Frame, r []Slot, in Instruction, pc int) bool {
	s := top.host
	if s == nil {
		s = &callbackSession{plain: true, results: r}
		fn := top.Fn
		s.start(f.state.Instance, f.state.activity, func(_ []Slot, _ callbackInvoker, r []Slot) {
			if in.Op == OpDirectCall {
				r[in.A].X.(DirectInvoker).call(f, r, in.D, in.B)
			} else if in.Op == opInstanceHost {
				fn.CallPlans[in.A].callInstance(f.state.Instance, r, in.D)
			} else {
				fn.invokeHost(f.state.Instance, r, in.D, in.A)
			}
		})
	}
	req, args, more := s.resume(f, top)
	if !more {
		if len(r) > 0 && &r[0] != &s.results[0] {
			copy(r, s.results)
		}
		return false
	}
	f.enter(req.fn, req.env, args, 0, pc-1)
	return true
}

func (f *Func) inCallback() bool {
	root := f.rootState()
	return root.callbacks != 0 || root.outerHost != nil
}

// Count until the host resumes, including a budget boundary immediately
// after its callback returns. An async wait can only fire retained calls.
func (f *Func) countHost(s *callbackSession, delta int) {
	if s != nil && s.phase == callbackActive {
		f.rootState().callbacks += delta
		f.state.parkedHosts += int32(delta)
	}
}

func (f *Func) takeHost(top *Frame) *callbackSession {
	s := top.host
	top.host = nil
	f.countHost(s, -1)
	return s
}

// A forwarded event can have more results than this host's own callbacks.
// Reuse the wrapper's exchange window when it fits, never its host literal.
func (fr *Frame) deliverReply(regs, values []Slot) {
	s := fr.host
	buf := s.one[:0]
	if !s.plain {
		start := fr.Base + int(fr.Fn.Code[0].A) + 1
		buf = regs[start : start : fr.Base+fr.Fn.Size-1]
	}
	s.slots = append(buf, values...)
}

func (i *Instance) stoppingHost() bool {
	return i.hostSession != nil && i.hostSession.phase == callbackStopping
}

func (cb *callbackSession) prepareStop(i *Instance) func() {
	if cb == nil {
		return nil
	}
	cb.phase = callbackStopping
	cb.failure, cb.origins, cb.slots = nil, nil, nil
	return func() {
		// Host defers can also invoke classes or callbacks retained from a
		// different session. Expose the stop only while those defers run.
		outer := i.hostSession
		i.hostSession = cb
		defer func() { i.hostSession = outer }()
		cb.stop()
	}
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
	return &Closure{Fn: f, cells: []any{&x}}
}
