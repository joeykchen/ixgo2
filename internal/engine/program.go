// Package engine links and executes register programs shared by the compiler and runtime.
// The public contracts for its shared types and host adapters live in
// github.com/joeykchen/ixgo2/runtime.
package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"go/token"
	"io"
	"maps"
	"math"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/engine/trace"
	"github.com/joeykchen/ixgo2/internal/vm"
)

type Variable struct {
	Index Reg
	Kind  Kind
}

// Keep only immutable contents in the program. Each instance owns any
// mutable slice, including a non-nil slice for an empty file.
type EmbeddedFile struct {
	Target Variable
	Data   string
	Tree   *storage.EmbeddedFS
}

// Every program retains all package initializers for New. A live REPL
// skips just the groups it already executed in an earlier input.
type Initializer struct {
	ID    Reg
	Prior bool
}

// Program holds reusable bytecode and host bindings.
type Program struct {
	code       Code
	debug      *debugDeclarations
	wordLeaves []vm.WordLeaf // indexed by function ID
}

// Code is assembled by the compiler or the image loader, then frozen for
// concurrent use. Image writers only read the published code.
type Code struct {
	Target      string                    // compile-time GOOS/GOARCH, independent of the current host
	ImageHeader [bytecode.HeaderSize]byte // version, word size and checksum of a loaded image
	MemoFields  map[Reg][]Kind
	ReplTypes   map[int]*DynamicType
	Tracker     *trace.ExecutionTracker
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

// SetMemoFields records a value receiver's cache key, including empty structs.
func (code *Code) SetMemoFields(id Reg, fields []Kind) {
	if code.MemoFields == nil {
		code.MemoFields = make(map[Reg][]Kind)
	}
	code.MemoFields[id] = fields
}

func newProgram(code Code) *Program  { return &Program{code: code, debug: new(debugDeclarations)} }
func CodeOf(p *Program) *Code        { return &p.code }
func ProgramOf(i *Instance) *Program { return i.program }

func State(f *Func) *funcState { return &f.state }

type Instance struct {
	handles        *storage.InternPool
	addresses      map[any]*Slot
	hooks          *funcHooks
	debug          func(DebugInfo)
	onPanic        func(*PanicInfo)
	onUnhandled    func(PanicError)
	callbackYield  func() bool
	callbackBudget int
	finalizers     *finalizerQueue
	waiters        *channelWaiters
	factoryValues  *factoryCache
	program        *Program
	globals        []Slot
	interrupt      vm.Interrupt
	// A negative count reserves the reset in RunInit. Positive counts
	// include synchronous reentry through other functions on the instance.
	active        atomic.Int32
	pendingInit   bool
	elideReady    bool
	closedStreams [3]bool
	exitCode      int
	epoch         uint64
	config        InstanceConfig
	selectBuf     selectBuffer // keep scratch space after hot fields
}

// SetCallbackYield sets the scheduler hook for script callbacks invoked
// after their registering host function returns. Each time such a callback
// uses budget instructions, yield may give other work a turn and return true
// to resume with the same budget. Nonpositive budgets use the instance default.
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

// InstanceConfig sets per-instance process state and instruction limits.
// NewWithConfig and Instantiate snapshot Args and Env before running script code.
type InstanceConfig struct {
	Args       []string          // nil defaults to []string{"main"}; an empty slice stays empty
	Env        map[string]string // nil starts with no environment variables
	Stdin      io.Reader         // nil reads EOF
	Stdout     io.Writer         // nil discards writes
	Stderr     io.Writer         // nil discards writes
	Budget     int               // instructions per call or resume; zero selects DefaultBudget
	InitBudget int               // instructions per initializer; zero inherits Budget
	MaxTasks   int               // live tasks per call group, including its root; zero uses DefaultMaxTasks
}

// New initializes independent script state. Captured Go host functions are shared.
func (p *Program) New() (*Instance, error) {
	return p.NewWithConfig(InstanceConfig{})
}

// NewWithConfig creates and initializes one instance.
func (p *Program) NewWithConfig(config InstanceConfig) (*Instance, error) {
	i, err := p.Instantiate(config)
	if err != nil {
		return nil, err
	}
	if err := i.initialize(false, returnExit); err != nil {
		return nil, err
	}
	return i, nil
}

// Instantiate allocates independent storage without running package code.
// Install hooks or bind functions before calling RunInit.
func (p *Program) Instantiate(config InstanceConfig) (*Instance, error) {
	if config.Budget < 0 || config.InitBudget < 0 {
		return nil, errors.New("ixgo2: negative instruction budget")
	}
	// A group needs room for its root and a scheduled GC callback.
	if config.MaxTasks < 0 || config.MaxTasks == 1 {
		return nil, errors.New("ixgo2: MaxTasks must be zero or at least two")
	}
	config.Budget = cmp.Or(config.Budget, DefaultBudget)
	config.InitBudget = cmp.Or(config.InitBudget, config.Budget)
	for key, value := range config.Env {
		if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, 0) {
			return nil, errors.New("ixgo2: invalid environment entry")
		}
	}
	config.Args = slices.Clone(config.Args)
	config.Env = maps.Clone(config.Env)
	i := &Instance{
		program: p, config: config, pendingInit: true,
		globals: make([]Slot, p.code.GlobalCount), elideReady: p.code.Tracker == nil,
	}
	p.prepare(i, 0)
	return i, nil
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
	return i.initialize(false, unwindExit)
}

func (p *Program) prepare(i *Instance, first int) {
	if p.code.Finalizers && i.finalizers == nil {
		i.finalizers = newFinalizerQueue()
	}
	for index, t := range p.code.Aggregates {
		if int(index) >= first {
			i.globals[index] = storage.Copy(t.zero)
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
func (i *Instance) initialize(incremental bool, mode exitMode) error {
	i.pendingInit = false
	defer func() { i.config.Args, i.config.Env = nil, nil }()
	p := i.program
	for _, init := range p.code.Init {
		if incremental && init.Prior {
			continue
		}
		fn := NewFunc(i, p.code.Funcs[init.ID])
		fn.Budget = i.config.InitBudget
		if err := fn.runOnce(mode); err != nil {
			return fmt.Errorf("initialization: %w", err)
		}
		if i.interrupt.Stopped() {
			break
		}
	}
	return nil
}

// SessionGlobalCount includes unnamed slots allocated by failed initializers.
// New inputs must append after them even if an escaped value is their only user.
func SessionGlobalCount(i *Instance) int {
	if i == nil {
		return 0
	}
	return len(i.globals)
}

// Global pointers must not move when later inputs add variables. Reserve
// the full slot range only once addresses can escape from this session.
func ExtendSession(i *Instance, p *Program, budget int) (session *Instance, err error) {
	if i == nil {
		// A host may retain a callback even when the first input fails.
		// Its private instance must keep the callback's program.
		i = &Instance{config: InstanceConfig{Budget: DefaultBudget}}
	} else {
		prev := i.program
		defer func() {
			if session == nil {
				// Roll back names even if an observer panics. Writes may
				// retain pointers or closures reading new slots by index.
				i.program = prev
			}
		}()
	}
	first, capacity := len(i.globals), p.code.GlobalCount
	if cap(i.globals) < math.MaxUint16 && (p.code.Symbols != nil || p.takesGlobalAddress()) {
		capacity = math.MaxUint16
	}
	i.globals = slices.Grow(i.globals, capacity-first)[:p.code.GlobalCount]
	i.program = p
	p.prepare(i, first)
	i.config.InitBudget = budget
	if err := i.initialize(true, returnExit); err != nil {
		return nil, err
	}
	return i, nil
}

func (p *Program) takesGlobalAddress() bool {
	for _, fn := range p.code.Funcs {
		for _, in := range fn.Code {
			if in.Op == OpGlobalAddr {
				return true
			}
		}
	}
	return false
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
	value, err := i.expose(storage.Read(i.globals[v.Index]), v.Kind)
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
	storage.Store(&i.globals[v.Index], i.inputSlot(value))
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
	fn := &Func{Budget: i.config.Budget}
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
	DefaultBudget   = 1_000_000
	MaxCallFrames   = 8192
	MaxFunctions    = trace.MaxFunctions
	MaxInstructions = trace.MaxInstructions
	DefaultMaxTasks = 1024
	MaxSlots        = storage.MaxSlots
	MaxElements     = storage.MaxElements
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
	ErrMemoDisabled   = errors.New("ixgo2: memoization unavailable in ixgo2_nomemo build")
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
	activity  *trace.Activity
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
	waiting       *channelWait
	hostScratch   *hostScratch
	floatBoxCache *boxCache
	intBoxCache   *boxCache
	locals        []Slot
	freeDefers    *deferred
	deferCacheLen int // cached records plus argument capacity in slots
	freePanic     *scriptPanic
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
	history     *trace.History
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
func (f *Func) CallContext(ctx context.Context, args ...Value) (result Value, err error) {
	if err := f.begin(); err != nil {
		return Value{}, err
	}
	defer f.end()
	if f.suspended() {
		return Value{}, ErrBusy
	}
	entry := f.state.Entry
	// Word layouts admit only fixed scalar parameters. Keep normal
	// arity errors and validate every argument before changing registers.
	if f.state.Words != nil && len(args) == len(entry.Params) {
		for j, k := range entry.Params {
			if args[j].k != k {
				return Value{}, f.argumentError(j, k, args[j])
			}
		}
		for j := range args {
			f.state.Words[j] = packWord(&args[j].slot)
		}
	} else {
		args, err := f.prepareArgs(args)
		if err != nil {
			return Value{}, err
		}
		for j, v := range args {
			if f.state.Entry.Params[j] == InterfaceKind {
				// An explicitly bound stream remains a host value, even if
				// its concrete scalar type also has a script binding.
				f.state.Regs[j] = v.slot
			} else {
				f.state.Regs[j] = f.state.Instance.inputSlot(v)
			}
		}
	}
	f.pushEntry()
	err = f.run(ctx, &result)
	return result, err
}

// Arguments are already in the entry registers or packed word window.
func (f *Func) pushEntry() {
	f.state.epoch = f.state.Instance.epoch
	if f.state.Words != nil {
		// NewFunc reserves the root frame and initializes its literals.
		f.state.Frames = f.state.Frames[:1]
		f.state.Frames[0] = Frame{Fn: f.state.Entry}
		return
	}
	f.state.Push(f.state.Entry, 0, 0)
	if f.state.env != nil {
		f.state.env.install(f.state.Regs, false)
	}
}

func (f *Func) Resume() (Value, error) {
	return f.ResumeContext(nil)
}

// ResumeContext supplies a context for this resume only. No previous
// context is retained across a budget suspension or explicit yield.
func (f *Func) ResumeContext(ctx context.Context) (result Value, err error) {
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
	err = f.run(ctx, &result)
	return result, err
}

// Cancel discards suspended frames. Global writes and host effects are preserved.
// All tasks detach before frame hooks, tracker notifications and parked host
// defers run. A panic in any of them still allows the remaining cleanup to run.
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

func (f *callStack) Push(fn *Function, base int, dst Reg) {
	f.Frames = append(f.Frames, Frame{Fn: fn, Base: base, nextBase: base + fn.Size, dst: dst})
	if len(fn.Literals) == 0 {
		return
	}
	regs := f.Regs[base : base+fn.Size]
	literals := fn.Literals
	if len(fn.intLits) != 0 {
		for _, l := range fn.intLits {
			r := &regs[l.index]
			r.Kind = vm.IntKind
			r.I = l.val
		}
		literals = fn.otherLits
	}
	for j := range literals {
		l := &literals[j]
		regs[l.Index] = l.Val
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
// It returns the script exit status, or 2 and an error on failure. It
// uses the instance budget and returns ErrBusy if a call is running.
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
