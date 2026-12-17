// Package engine links and executes register programs shared by the compiler and runtime.
// The public contracts for its shared types and host adapters live in
// github.com/goplus/ixgo2/runtime.
package engine

import (
	"context"
	"errors"
	"fmt"
	"go/token"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/goplus/ixgo2/internal/bytecode"
	"github.com/goplus/ixgo2/internal/typetable"
	"github.com/goplus/ixgo2/internal/vm"
)

type Variable struct {
	Index Reg
	Kind  Kind
}

// Every program retains all package initializers for New. A live REPL
// skips just the groups it already executed in an earlier input.
type Initializer struct {
	ID    Reg
	Prior bool
}

// Program holds reusable bytecode and host bindings.
type Program struct {
	code Code
}

// Code is assembled by the compiler or the image loader, then frozen for
// concurrent use. Only the engine and compiler may access its storage.
type Code struct {
	ImageHeader [bytecode.HeaderSize]byte // version, word size and checksum of a loaded image
	EncodeDebug func([]any) (typetable.Table, error)
	MemoFields  map[Reg][]Kind
	ReplTypes   map[int]*DynamicType
	Tracker     *ExecutionTracker
	Symbols     *HostSymbols
	Finalizers  bool
	Files       *token.FileSet
	Tracing     bool
	GlobalCount int
	Globals     map[string]Variable
	Funcs       []*Function
	Names       map[string]Reg
	Init        []Initializer
	Aggregates  map[Reg]globalTemplate
	Embedded    []EmbeddedFile
	CallbackIDs map[string]int
	Reflected   map[Type]*DynamicType
	Exports     *nativeExports

	scopeDigests []string // compile-time provenance, retained across relinks
}

func newProgram(code Code) *Program { return &Program{code: code} }
func CodeOf(p *Program) *Code       { return &p.code }

type Instance struct {
	addresses      map[any]*Slot
	hooks          *funcHooks
	debug          func(DebugInfo)
	onPanic        func(*PanicInfo)
	onUnhandled    func(PanicError)
	callbackYield  func() bool
	callbackBudget int
	finalizers     *finalizerQueue
	waiters        channelWaiters
	factoryValues  *factoryCache
	program        *Program
	globals        []Slot
	interrupt      vm.Interrupt
	// A negative count reserves the reset in RunInit. Positive counts
	// include synchronous reentry through other functions on the instance.
	active      atomic.Int32
	pendingInit bool
	elideReady  bool
	exitCode    int
	epoch       uint64
	selectBuf   selectBuffer // keep scratch space after hot fields
}

// SetCallbackYield sets the scheduler hook for script callbacks invoked
// after their registering host function returns. Each time such a callback
// uses budget instructions, yield may give other work a turn and return true
// to resume with the same budget. Nonpositive budgets use DefaultBudget.
// A nil hook or false return cancels the invocation with ErrBudget. A panic
// cancels the invocation and propagates to the caller.
//
// Synchronous callbacks use their caller's budget. Func.GoFunc, explicit
// yields and blocked operations are unaffected. As with other hooks,
// serialize installation with execution on this instance.
func (i *Instance) SetCallbackYield(budget int, yield func() bool) {
	i.callbackBudget, i.callbackYield = budget, yield
}

// Abort stops this instance until RunInit. It may be called concurrently.
// Active calls stop at a host boundary or the next polling interval.
// Resume or Cancel a suspended call to release its frames. A running host
// function must return before the VM can stop. Use Program.New for fresh globals.
func (i *Instance) Abort() { i.interrupt.Stop() }

// New initializes independent script state. Captured Go host functions are shared.
func (p *Program) New() (*Instance, error) {
	return p.NewWithInitBudget(DefaultBudget)
}

// NewWithInitBudget applies a positive instruction limit to the package
// variable initializers as a group and separately to each init function.
// Functions subsequently bound by the caller still use DefaultBudget.
func (p *Program) NewWithInitBudget(budget int) (*Instance, error) {
	if budget < 1 {
		return nil, fmt.Errorf("initialization budget must be positive")
	}
	i := p.Instantiate()
	if err := i.initialize(budget, false, returnExit); err != nil {
		return nil, err
	}
	return i, nil
}

// Instantiate allocates the instance without running package code. It
// allows binding functions, installing hooks and observing zero values
// before RunInit. Use New when no setup is needed before initialization.
func (p *Program) Instantiate() *Instance {
	i := &Instance{program: p, globals: make([]Slot, p.code.GlobalCount), pendingInit: true, elideReady: p.code.Tracker == nil}
	p.prepare(i, 0)
	return i
}

func (i *Instance) updateElide() {
	i.elideReady = i.debug == nil && i.onPanic == nil && i.hooks == nil && (i.program == nil || i.program.code.Tracker == nil)
}

// RunInit clears an abort and runs the package initializers at most once.
// It preserves globals, captures, bindings and the tracker's closed state.
// RunInit returns ErrBusy if an invocation is running.
func (i *Instance) RunInit() error {
	if !i.active.CompareAndSwap(0, -1) {
		return ErrBusy
	}
	i.exitCode = 0
	if i.interrupt.Reset() {
		i.epoch++
		i.waiters = nil
	}
	i.active.Store(1)
	defer i.active.Add(-1)
	if !i.pendingInit {
		return nil
	}
	return i.initialize(DefaultBudget, false, unwindExit)
}

func (p *Program) prepare(i *Instance, first int) {
	if p.code.Finalizers && i.finalizers == nil {
		i.finalizers = newFinalizerQueue()
	}
	for index, t := range p.code.Aggregates {
		if int(index) >= first {
			i.globals[index] = copySlot(t.zero)
		}
	}
	for _, file := range p.code.Embedded {
		g := file.Target
		if int(g.Index) < first {
			continue
		}
		if file.Tree != nil {
			i.globals[g.Index].X.(Fields)[0].X = file.Tree
		} else if g.Kind == ByteSlice {
			i.globals[g.Index].X = []byte(file.Data)
		} else {
			i.globals[g.Index] = vm.Str(file.Data)
		}
	}
}

// An initializer that fails can already have performed external effects.
// Neither a retry nor an abort may replay it.
func (i *Instance) initialize(budget int, incremental bool, mode exitMode) error {
	i.pendingInit = false
	p := i.program
	for _, init := range p.code.Init {
		if incremental && init.Prior {
			continue
		}
		fn := NewFunc(i, p.code.Funcs[init.ID])
		fn.Budget = budget
		if err := fn.runOnce(mode); err != nil {
			return fmt.Errorf("initialization: %w", err)
		}
		if i.interrupt.Stopped() {
			break
		}
	}
	return nil
}

func (p *Program) lookupGlobal(name string) (Variable, bool) {
	v, ok := p.code.Globals[p.code.Symbols.Key(name)]
	return v, ok
}

func (i *Instance) Global(name string) (Value, bool) {
	v, ok := i.program.lookupGlobal(name)
	if !ok || v.Kind.ScriptOnly() {
		return Value{}, false
	}
	value, err := i.expose(readStorage(i.globals[v.Index]), v.Kind)
	if s := i.program.code.Exports; s != nil && err == nil {
		s.tag(&value, nil, int(v.Index))
	}
	return value, err == nil
}

func (i *Instance) SetGlobal(name string, value Value) error {
	v, ok := i.program.lookupGlobal(name)
	if !ok {
		return fmt.Errorf("unknown global %q", name)
	}
	if v.Kind.ScriptOnly() {
		return fmt.Errorf("%s globals are script-only", v.Kind)
	}
	if v.Kind == Callable {
		return fmt.Errorf("setting script functions from the host is unsupported")
	}
	if !v.Kind.accepts(value.k) {
		return fmt.Errorf("%s: expected %s, got %s", name, v.Kind, value.k)
	}
	storeStorage(&i.globals[v.Index], i.inputSlot(value))
	return nil
}

// HasFunction reports whether name resolves to a function entry.
// Bind additionally checks that its signature is callable by the host.
func (p *Program) HasFunction(name string) bool {
	_, ok := p.code.Names[p.code.Symbols.Key(name)]
	return ok
}

// Bind resolves a function once. Reuse the result across frames.
func (i *Instance) Bind(name string) (*Func, error) {
	n, ok := i.program.code.Names[i.program.code.Symbols.Key(name)]
	if !ok {
		return nil, fmt.Errorf("unknown function %q", name)
	}
	return BindFunction(i, i.program.code.Funcs[n])
}

func NewFunc(i *Instance, f *Function) *Func {
	fn := &Func{Budget: DefaultBudget}
	fn.state.Instance, fn.state.Entry = i, f
	fn.state.Frames = make([]Frame, 0, 4)
	if f.Scalar {
		fn.initWords(f, 0)
	} else {
		fn.state.Regs = make([]Slot, f.Size)
	}
	return fn
}

const (
	DefaultBudget = 1_000_000
	MaxCallFrames = 8192
	MaxTasks      = 1024
	MaxSlots      = 1 << 20
	MaxElements   = 1 << 22
	// Give byte buffers the same payload ceiling as []int64.
	maxByteLength = MaxElements * 8
)

// ExitError reports a script's os.Exit call, including a zero or negative
// code. It terminates only the current invocation and skips all its defers.
type ExitError struct {
	Code int
}

func (e *ExitError) Error() string { return fmt.Sprintf("ixgo2: script exited with code %d", e.Code) }

var (
	// ErrGoexitDeadlock reports runtime.Goexit after all script defers have
	// run. The interpreter has no other runnable script goroutine.
	ErrGoexitDeadlock = errors.New("fatal error: no goroutines (main called runtime.Goexit) - deadlock!")
	ErrYield          = errors.New("ixgo2: execution yielded")
	ErrBudget         = errors.New("ixgo2: instruction budget exhausted")
	ErrBusy           = errors.New("ixgo2: function already running or suspended")
	ErrReleased       = errors.New("ixgo2: released function")
	ErrIdle           = errors.New("ixgo2: no suspended call")
)

type Func struct {
	Budget int
	// KeepWorkers preserves unfinished script goroutines after a normal
	// return. Call or Resume delivers the root result first. While
	// WorkersPending reports true, use Resume to run them or Cancel to
	// discard them. No script goroutine runs in the background.
	KeepWorkers bool
	// PropagateHostPanics allows host schedulers to unwind a script on cancellation.
	PropagateHostPanics bool
	running             atomic.Bool
	state               funcState
}

// Release can drop every reference while keeping the handle's guard intact.
type funcState struct {
	observing *debugValue
	activity  *execution
	Entry     *Function
	env       *Closure
	Instance  *Instance
	callStack
	owners        map[*heapObject]struct{}
	Cache         memoSession
	Words         []vm.Word
	epoch         uint64 // instance generation at Call, valid through suspension
	exitMode      exitMode
	group         *taskGroup
	waiting       bool
	inHostScratch bool
	hostScratch   [16]Slot
	floatBoxCache [16]floatBoxEntry
	intBoxCache   [16]intBoxEntry
	freeDefers    *deferred
	deferCacheLen int // cached records plus argument capacity in slots
	freePanic     *scriptPanic
}

type floatBoxEntry struct {
	bits uint64
	box  any
}

type intBoxEntry struct {
	val int
	box any
}

type Frame struct {
	Fn          *Function
	env         *Closure
	cachedFn    *Function
	cachedEnv   *Closure
	cachedFn2   *Function
	cachedEnv2  *Closure
	PC, Base    int
	nextBase    int
	cached2Base int
	dst         Reg
	MemoPeak    uint16 // largest memoized child stack, in memoBlock units
	deferred    bool
	observed    bool
	exiting     bool
	pending     *deferred
	fault       *scriptPanic
	history     *trace
}

func (fr *Frame) childBase() int {
	if fr.nextBase != 0 {
		return fr.nextBase
	}
	return fr.Base + fr.Fn.Size
}

func (f *Func) suspended() bool { return len(f.state.Frames) != 0 || f.state.group != nil }

// Claim the handle before reading its stack or any field cleared by Release.
// Different handles can reenter through the host, including iter.Pull. The
// caller still serializes access to the instance and its shared globals.
func (f *Func) begin() error {
	if f == nil {
		return ErrReleased
	}
	if !f.running.CompareAndSwap(false, true) {
		return ErrBusy
	}
	if f.state.Entry == nil {
		f.running.Store(false)
		return ErrReleased
	}
	active := &f.state.Instance.active
	if n := active.Load(); n < 0 || !active.CompareAndSwap(n, n+1) {
		f.running.Store(false)
		return ErrBusy
	}
	return nil
}

func (f *Func) end() {
	f.state.Instance.active.Add(-1)
	f.running.Store(false)
}

// Release detaches a bound function from its instance and any captured
// variables. Other handles remain valid. Cancel a suspended call first.
// Release is idempotent. Copies of the same handle return ErrReleased
// from Call and Resume. Serialize access with other uses of this instance.
func (f *Func) Release() error {
	if f == nil {
		return nil
	}
	if !f.running.CompareAndSwap(false, true) {
		return ErrBusy
	}
	defer f.running.Store(false)
	if f.suspended() {
		return ErrBusy
	}
	f.state = funcState{}
	f.Budget, f.KeepWorkers, f.PropagateHostPanics = 0, false, false
	return nil
}

// Call starts a fresh invocation. On ErrYield, ErrBudget or ErrWouldBlock,
// use Resume or Cancel.
// For a variadic parameter, pass individual values or a final slice of the
// declared type. The latter shares its backing array, as in a Go spread call.
// Use Pointer for *T parameters where T is a built-in scalar.
// Function arguments must be non-nil values from this instance with matching
// signatures. The callee shares captured cells but uses its own call stack.
func (f *Func) Call(args ...Value) (Value, error) {
	return f.CallContext(nil, args...)
}

// CallContext waits for blocked channel operations until ctx is canceled.
// Canceling ctx discards all tasks in this call and returns ctx.Err(). It
// cannot interrupt a host callback. A nil ctx keeps Call's nonblocking behavior.
// The instruction budget still applies, including across blocked operations.
func (f *Func) CallContext(ctx context.Context, args ...Value) (Value, error) {
	if err := f.begin(); err != nil {
		return Value{}, err
	}
	defer f.end()
	if f.suspended() {
		return Value{}, ErrBusy
	}
	args, err := f.prepareArgs(args)
	if err != nil {
		return Value{}, err
	}
	f.state.epoch = f.state.Instance.epoch
	if f.state.Words != nil {
		for j := range args {
			f.state.Words[j] = packWord(args[j].slot)
		}
		f.state.Frames = append(f.state.Frames, Frame{Fn: f.state.Entry})
		return f.run(ctx)
	}
	for j, v := range args {
		if v.k == Callable {
			v.slot.X = v.slot.X.(*Func).state.env
		}
		if f.state.Entry.Params[j] == InterfaceKind {
			// An explicitly bound stream remains a host value, even if
			// its concrete scalar type also has a script binding.
			f.state.Regs[j] = v.slot
		} else {
			f.state.Regs[j] = f.state.Instance.inputSlot(v)
		}
	}
	f.state.Push(f.state.Entry, 0, 0)
	if f.state.env != nil {
		f.state.env.install(f.state.Regs)
	}
	return f.run(ctx)
}

func (f *Func) Resume() (Value, error) {
	return f.ResumeContext(nil)
}

// ResumeContext supplies a context for this resume only. No previous
// context is retained across a budget suspension or explicit yield.
func (f *Func) ResumeContext(ctx context.Context) (Value, error) {
	if err := f.begin(); err != nil {
		return Value{}, err
	}
	defer f.end()
	if !f.suspended() {
		return Value{}, ErrIdle
	}
	// A restart must not continue a frame suspended before Abort.
	if f.state.epoch != f.state.Instance.epoch {
		f.discard()
		return f.abortedResult(), nil
	}
	return f.run(ctx)
}

// Cancel discards suspended frames. Global writes and host effects are preserved.
func (f *Func) Cancel() error {
	if err := f.begin(); err != nil {
		if err == ErrReleased {
			return nil
		}
		return err
	}
	defer f.end()
	f.discard()
	return nil
}

func (f *Func) discard() {
	f.state.owners = nil
	f.state.Cache.Reset()
	tasks := f.tasks()
	// Cleanup hooks may immediately enter another call on this instance.
	for _, task := range tasks {
		task.unpark()
	}
	var stops []func()
	for _, task := range tasks {
		stops = task.abandon(stops)
		task.restorePosition(0)
	}
	f.state.group = nil
	clear(f.state.Frames)
	f.state.Frames = f.state.Frames[:0]
	f.state.deferredSlots = 0
	clear(f.state.Regs)
	if f.state.Words != nil {
		f.state.Regs = nil
	}
	// Detach every continuation before running host cleanup. Preserve
	// inner-to-outer order even if a host defer panics.
	for j := len(stops) - 1; j >= 0; j-- {
		defer stops[j]()
	}
}

func (f *callStack) Push(fn *Function, base int, dst Reg) {
	f.Frames = append(f.Frames, Frame{Fn: fn, Base: base, nextBase: base + fn.Size, dst: dst})
	if len(fn.intLits) != 0 || len(fn.otherLits) != 0 {
		regs := f.Regs[base : base+fn.Size]
		for _, l := range fn.intLits {
			r := &regs[l.index]
			r.Kind = vm.IntKind
			r.I = l.val
		}
		for j := range fn.otherLits {
			l := &fn.otherLits[j]
			regs[l.Index] = l.Val
		}
		return
	}
	if len(fn.Literals) != 0 {
		regs := f.Regs[base : base+fn.Size]
		for j := range fn.Literals {
			l := &fn.Literals[j]
			regs[l.Index] = l.Val
		}
	}
}

// Arguments and results must tolerate overlapping register windows.
func copyRegisters[T Slot | vm.Word](dst, src []T) {
	switch len(src) {
	case 1:
		dst[0] = src[0]
	case 2:
		dst[0], dst[1] = src[0], src[1]
	default:
		copy(dst, src)
	}
}

// ExitCode reports the last unhandled os.Exit through RunInit or RunMain.
// RunInit clears it even when the package has already been initialized.
func (i *Instance) ExitCode() int { return i.exitCode }

// RunMain executes main without implicitly initializing the instance.
// It returns the script exit status, or 2 and an error on failure. Like
// RunInit it uses DefaultBudget and returns ErrBusy if a call is running.
// Bind main to manage a continuation.
func (i *Instance) RunMain() (int, error) {
	if !i.active.CompareAndSwap(0, 1) {
		return 2, ErrBusy
	}
	defer i.active.Add(-1)
	if !i.interrupt.Stopped() {
		main, ok := i.program.code.Names[i.program.code.Symbols.Key("main")]
		if !ok {
			return 2, errors.New("no function main")
		}
		if err := NewFunc(i, i.program.code.Funcs[main]).runOnce(unwindExit); err != nil {
			return 2, err
		}
	}
	return i.exitCode, nil
}

type exitMode bool

const (
	returnExit exitMode = false // bound calls report *ExitError immediately
	unwindExit exitMode = true  // program entry runs defers before stopping the instance
)

// Only the outer entry point consumes an unrecovered exit. Keep its
// payload distinct from ordinary script panics, including panic(int).
type programExit int

func (f *Func) runOnce(mode exitMode) error {
	f.state.exitMode = mode
	_, err := f.Call()
	if err == nil {
		return nil
	}
	f.Cancel() // a one-shot entry never hands a continuation to the caller
	if failure, ok := err.(*PanicError); ok && mode == unwindExit {
		if code, ok := failure.Value.(programExit); ok {
			f.state.Instance.exitCode = int(code)
			f.state.Instance.Abort()
			return nil
		}
	}
	return err
}

// A single-stack call needs no queue until it spawns its first worker.
type taskGroup struct {
	queue       vm.RunQueue[*Func]
	finalizer   *Func
	slots       int
	workersOnly bool
}

func (f *Func) tasks() []*Func {
	if f.state.group == nil {
		return []*Func{f}
	}
	return f.state.group.queue.Tasks()
}

// WorkersPending reports whether the root has returned and its workers
// are still suspended. A successful final Resume returns a zero Value.
func (f *Func) WorkersPending() bool {
	return f.state.group != nil && f.state.group.workersOnly
}

func (g *taskGroup) full(fn *Function) bool {
	return len(g.queue.Tasks()) >= MaxTasks || g.slots+fn.Size > MaxSlots
}

func (f *Func) spawn(fn *Function, env *Closure, args []Slot) *Func {
	if fn == nil {
		panic("go of nil func value")
	}
	if f.state.group == nil {
		f.state.group = new(taskGroup)
		f.state.group.queue.Add(f)
	}
	g := f.state.group
	if g.full(fn) {
		panic("script goroutine limit exceeded")
	}
	child := &Func{PropagateHostPanics: f.PropagateHostPanics}
	child.state.Instance, child.state.group = f.state.Instance, g
	child.state.Entry, child.state.exitMode = fn, f.state.exitMode
	child.state.Regs = make([]Slot, fn.Size)
	copy(child.state.Regs, args)
	child.state.Push(fn, 0, 0)
	if env != nil {
		env.install(child.state.Regs)
	}
	g.queue.Add(child)
	g.slots += fn.Size
	return child
}

// Poll only at bounded slices, not in the interpreter's hot dispatch path.
// A blocked instruction already consumed one unit. Committing it on wakeup
// must neither charge it again nor start a fresh budget.
func (f *Func) runContext(ctx context.Context, left int) (Value, error) {
	quantum := 16384
	var deadline time.Time
	var timed bool
	if ctx != nil {
		deadline, timed = ctx.Deadline()
		quantum = 1024
	}
	for left > 0 && !f.state.Instance.interrupt.Stopped() {
		if ctx != nil {
			// A busy Wasm event loop can delay the deadline callback.
			cancel := ctx.Err()
			if cancel == nil && timed && !time.Now().Before(deadline) {
				cancel = context.DeadlineExceeded
			}
			if cancel != nil {
				f.discard()
				return Value{}, cancel
			}
		}
		slice := min(quantum, left)
		left -= slice
		v, err := f.runSlice(&slice)
		left += slice
		switch err {
		case ErrBudget:
			if runtime.GOOS == "js" && left > 0 {
				runtime.Gosched()
			}
		case ErrWouldBlock:
			if ctx == nil {
				return v, err
			}
			if err = Wait(f, ctx); err != nil {
				f.discard()
				return Value{}, err
			}
		default:
			return v, err
		}
	}
	return Value{}, ErrBudget
}

func (g *taskGroup) run(root *Func, remaining *int) (result Value, err error) {
	left := *remaining
	keep := false
	defer func() {
		*remaining = left
		if !keep && err != ErrBudget && err != ErrYield && err != ErrWouldBlock {
			root.discard()
		}
	}()
	for left > 0 {
		task, limit := g.queue.Next(left)
		var dst *Value
		if task == root {
			dst = &result
		}
		unused := limit
		// Keep a previous suspension out of the cleanup decision if a
		// host panic interrupts the following task.
		err = nil
		err = task.execute(&unused, dst)
		if root.state.Instance.interrupt.Stopped() && err == ErrBudget {
			return Value{}, err
		}
		used := limit - unused
		left -= used
		if g.queue.Charge(used, err == ErrWouldBlock) {
			return Value{}, ErrWouldBlock
		}
		switch err {
		case nil, ErrGoexitDeadlock:
			if len(task.state.Frames) != 0 {
				break
			}
			if task == root && err == nil {
				keep = root.KeepWorkers && g.remove(root)
				g.workersOnly = keep
				return result, nil
			}
			if !g.remove(root) {
				if g.workersOnly {
					return Value{}, nil
				}
				return Value{}, ErrGoexitDeadlock
			}
		case ErrBudget, ErrWouldBlock:
		default:
			return Value{}, err
		}
		if g.queue.Expired() {
			g.queue.Rotate(len(task.state.Frames) > 0 && task.state.Frames[len(task.state.Frames)-1].Fn.Atomic)
		}
	}
	return Value{}, ErrBudget
}

func (g *taskGroup) remove(root *Func) bool {
	task := g.queue.Remove()
	if task != root {
		g.slots -= task.state.Entry.Size
	}
	if task == g.finalizer {
		g.finalizer = nil
	}
	// A finished worker may make room for more pending GC callbacks.
	if q := root.state.Instance.finalizers; q != nil {
		q.schedule(root)
	}
	return len(g.queue.Tasks()) != 0
}
