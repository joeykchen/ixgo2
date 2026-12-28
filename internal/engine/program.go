// Package engine links and executes register programs shared by the compiler and runtime.
// The public contracts for its shared types and host adapters live in
// github.com/joeykchen/ixgo2/runtime.
package engine

import (
	"cmp"
	"errors"
	"fmt"
	"go/token"
	"io"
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
	classes    []classLayout // root followed by works in registration order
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
	// Classes is immutable project metadata. It is nil for ordinary programs.
	Classes *bytecode.ClassPlan
	// GroupShapes retains a work's zero layout only for group copy hooks
	// that need to distinguish fixed arrays from allocated slices.
	GroupShapes []*RecordShape

	scopeDigests []string // compile-time provenance, retained across relinks
}

// SetMemoFields records a value receiver's cache key, including empty structs.
func (code *Code) SetMemoFields(id Reg, fields []Kind) {
	if code.MemoFields == nil {
		code.MemoFields = make(map[Reg][]Kind)
	}
	code.MemoFields[id] = fields
}

func newProgram(code Code) *Program {
	return &Program{code: code, debug: new(debugDeclarations), classes: linkClasses(code.Classes, code.GroupShapes)}
}

func CodeOf(p *Program) *Code        { return &p.code }
func ProgramOf(i *Instance) *Program { return i.program }

// Classes returns an independent copy of the project metadata, if present.
// The copy prevents callers from changing another program or instance view.
func (p *Program) Classes() *bytecode.ClassPlan {
	if p == nil {
		return nil
	}
	return p.code.Classes.Clone()
}

type Instance struct {
	hostSession    *callbackSession
	handles        *storage.InternPool
	mapKeys        *storage.InternPool
	addresses      map[any]*Slot
	constructed    constructedTypes
	hooks          *funcHooks
	debug          func(DebugInfo)
	onPanic        func(*PanicInfo)
	onUnhandled    func(PanicError)
	stats          *ExecutionStats
	callbackYield  func() bool
	callbackBudget int
	idleSlotCall   *Func
	idleWordCall   *Func
	finalizers     *finalizerQueue
	waiters        *channelWaiters
	factoryValues  *factoryCache
	process        *processState
	env            map[string]string // live os.env, distinct from the startup snapshot
	program        *Program
	globals        []Slot
	interrupt      vm.Interrupt
	// A negative count reserves the reset in RunInit. Positive counts
	// include synchronous reentry through other functions on the instance.
	active        atomic.Int32
	elideReady    bool
	closedStreams uint8 // one bit per standard file descriptor
	exited        bool
	printToStdout bool
	exitCode      int
	epoch         uint64
	config        instanceLimits
	selectBuf     selectBuffer // keep scratch space after hot fields
}

// Program returns the immutable program that owns this instance.
func (i *Instance) Program() *Program {
	if i == nil {
		return nil
	}
	return i.program
}

// Classes returns the immutable class metadata associated with this instance.
func (i *Instance) Classes() *bytecode.ClassPlan {
	if i == nil || i.program == nil {
		return nil
	}
	return i.program.Classes()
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

// Execution limits are used by every instance, even without process I/O.
type instanceLimits struct {
	Budget, InitBudget, MaxTasks, MaxCallFrames int
}

// InstanceConfig sets per-instance process state and instruction limits.
// NewWithConfig and Instantiate snapshot Args and Env before running script code.
type InstanceConfig struct {
	Host          any               // supplied unchanged to contextual adapters, including during initialization
	Args          []string          // nil defaults to []string{"main"}; an empty slice stays empty
	Env           map[string]string // nil starts with no environment variables
	Stdin         io.Reader         // nil reads EOF
	Stdout        io.Writer         // nil discards writes
	Stderr        io.Writer         // nil discards writes
	PrintToStdout bool              // route builtin printers and fmt.Print, Println and Printf to Stdout
	Budget        int               // instructions per call or resume; zero selects DefaultBudget
	InitBudget    int               // instructions per initializer; zero inherits Budget
	MaxTasks      int               // live tasks per call group, including its root; zero uses DefaultMaxTasks
	MaxCallFrames int               // frames per task, including its entry; zero uses DefaultMaxCallFrames

	// LookupEnv resolves missing keys for os.Getenv and os.LookupEnv.
	// Instance entries shadow it. Environ and writes use only the private map.
	LookupEnv func(string) (string, bool)

	// Getenv replaces os.Getenv alone, including reads of private keys.
	// For a fallback shared by both environment readers, use LookupEnv.
	// An explicit os.Getenv binding takes precedence over either option.
	Getenv func(string) string
}

// New initializes independent script state. Captured Go host functions are shared.
func (p *Program) New() (*Instance, error) {
	return p.NewWithConfig(InstanceConfig{})
}

// RunMain runs initialization and main in a fresh instance. An unrecovered
// os.Exit in either phase returns its status and no error. Other failures
// return status 2 and an error. Use Instantiate to install hooks before init.
func (p *Program) RunMain() (int, error) {
	return p.RunMainWithConfig(InstanceConfig{})
}

// RunMainWithConfig is RunMain with per-run process state and budgets.
func (p *Program) RunMainWithConfig(config InstanceConfig) (int, error) {
	return Execution{Code: p, Config: config}.RunMain()
}

// NewWithConfig creates and initializes one instance.
func (p *Program) NewWithConfig(config InstanceConfig) (*Instance, error) {
	i, err := p.Instantiate(config)
	if err != nil {
		return nil, err
	}
	if err := i.initialize(false, returnExit); err != nil {
		// A failed initializer may already have exported host callbacks.
		i.Abort()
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
	if config.MaxCallFrames < 0 || config.MaxCallFrames > MaxCallFrames {
		return nil, fmt.Errorf("ixgo2: MaxCallFrames must be between 0 and %d", MaxCallFrames)
	}
	// os.initialState supplies a private writable map when the script needs it.
	if len(config.Env) == 0 {
		config.Env = nil
	} else if !validEnvironment(config.Env) {
		return nil, errors.New("ixgo2: invalid environment entry")
	}
	budget := cmp.Or(config.Budget, DefaultBudget)
	i := allocInstance(&config)
	i.config = instanceLimits{
		Budget: budget, InitBudget: cmp.Or(config.InitBudget, budget),
		MaxTasks: config.MaxTasks, MaxCallFrames: config.MaxCallFrames,
	}
	i.printToStdout = config.PrintToStdout
	i.globals = make([]Slot, p.code.GlobalCount)
	p.prepare(i, 0)
	return i, nil
}

// The current program owns the tracker, including during REPL initialization
// and after rollback to the last successful input.
func (i *Instance) installProgram(p *Program) {
	i.program = p
	i.updateElide()
}

func (i *Instance) updateElide() {
	i.elideReady = i.hooks == nil && !i.observesExecution()
}

// Selective frame hooks are checked separately against their target names.
func (i *Instance) observesExecution() bool {
	return i.debug != nil || i.onPanic != nil || i.program != nil && i.program.code.Tracker != nil
}

// RunInit clears an abort and runs the package initializers at most once.
// It preserves globals, captures, bindings and the tracker's closed state.
// RunInit returns ErrBusy if an invocation is running.
func (i *Instance) RunInit() error {
	if !i.active.CompareAndSwap(0, -1) {
		return ErrBusy
	}
	i.exitCode, i.exited = 0, false
	if i.interrupt.Reset() {
		i.epoch++
		i.waiters = nil
	}
	i.active.Store(1)
	defer i.active.Add(-1)
	// Instantiate always assigns a positive initial budget.
	if i.config.InitBudget == 0 {
		return nil
	}
	return i.initialize(false, unwindExit)
}

// An initializer that fails can already have performed external effects.
// Neither a retry nor an abort may replay it.
func (i *Instance) initialize(incremental bool, mode exitMode) error {
	budget := i.config.InitBudget
	i.config.InitBudget = 0
	if p := i.process; p != nil {
		defer func() { p.args, p.env = nil, nil }()
	}
	p := i.program
	for _, init := range p.code.Init {
		if incremental && init.Prior {
			continue
		}
		fn := NewFunc(i, p.code.Funcs[init.ID])
		fn.Budget = budget
		if _, err := fn.callOnce(mode); err != nil {
			return fmt.Errorf("initialization: %w", err)
		}
		if i.interrupt.Stopped() {
			break
		}
	}
	return nil
}

func (p *Program) functionID(name string) (Reg, bool) {
	id, ok := p.code.Names[p.code.Symbols.Key(name)]
	return id, ok
}

// HasFunction reports whether name resolves to a function entry.
// Bind additionally checks that its signature is callable by the host.
func (p *Program) HasFunction(name string) bool {
	_, ok := p.functionID(name)
	return ok
}

// Bind resolves a function once. Reuse the result across frames.
func (i *Instance) Bind(name string) (*Func, error) {
	entry, err := ResolveEntry(i, name)
	if err != nil {
		return nil, err
	}
	return NewFunc(i, entry), nil
}

// ResolveEntry validates a host entry without allocating an execution stack.
func ResolveEntry(i *Instance, name string) (*Function, error) {
	n, ok := i.program.functionID(name)
	if !ok {
		return nil, fmt.Errorf("unknown function %q", name)
	}
	f := i.program.code.Funcs[n]
	if err := f.checkBind(); err != nil {
		return nil, err
	}
	return f, nil
}

// CallOnce invokes name with the instance budget and the exit behavior of
// Func.Call. A suspension is canceled before its original error is returned.
// Use Bind for a reusable handle or to resume a suspended call.
func (i *Instance) CallOnce(name string, args ...Value) (Value, error) {
	f, err := i.Bind(name)
	if err != nil {
		return Value{}, err
	}
	defer f.Release()
	return f.callOnce(returnExit, args...)
}

const (
	DefaultBudget        = 1_000_000
	DefaultMaxCallFrames = 8192
	// Leave room for register blocks in the uint16 memoized subtree cost.
	MaxCallFrames   = 1 << 15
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

// Exited reports whether an unrecovered os.Exit stopped RunInit or RunMain,
// including os.Exit(0). A host Abort and an ExitError from Func.Call do not
// set it. RunInit clears the previous exit before running any initializers.
func (i *Instance) Exited() bool { return i.exited }

// ExitCode returns the script's exit status. Use Exited to distinguish
// an explicit zero status from normal completion.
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
		main, ok := i.program.functionID("main")
		if !ok {
			return 2, errors.New("no function main")
		}
		if _, err := NewFunc(i, i.program.code.Funcs[main]).callOnce(unwindExit); err != nil {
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

func (f *Func) callOnce(mode exitMode, args ...Value) (Value, error) {
	f.state.exitMode = mode
	result, err := f.Call(args...)
	if err == nil {
		return result, nil
	}
	f.Cancel() // No continuation escapes a one-shot call.
	if failure, ok := err.(*PanicError); ok && mode == unwindExit {
		if code, ok := failure.Value.(programExit); ok {
			f.state.Instance.exitCode, f.state.Instance.exited = int(code), true
			f.state.Instance.Abort()
			return Value{}, nil
		}
	}
	return result, err
}
