// Package runtime links and executes ixgo2 bytecode independently of the source compiler.
//
// Load a trusted image with [LoadBytecode] or [LoadOptions]. Goroutines
// can share a [Program] and create an independent [Instance] for each run.
// Use Instance.CallOnce for a single call, bind a [Func] for recurring
// events, or use RunMain for an application.
//
// [MarshalBytecode] and [MarshalEntryPoints] are free functions so a host
// that uses reflection can still omit the bytecode writer at link time.
package runtime

import (
	"errors"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/image"
	"github.com/joeykchen/ixgo2/internal/engine/trace"
	"github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/reflectx"
)

// PanicError is an unrecovered script panic. Value is the active payload,
// even when a deferred call panicked while handling an earlier failure.
type PanicError = engine.PanicError

// ClassPlan is immutable project metadata emitted by class-aware hosts.
// Ordinary programs return nil from Program.Classes and Instance.Classes.
type ClassPlan = bytecode.ClassPlan
type Class = bytecode.Class
type ClassField = bytecode.ClassField
type ClassGroup = bytecode.ClassGroup

// ClassModel connects native storage to the VM's class entry. Generated
// framework bindings supply it once, independently of the number of projects.
type ClassModel = engine.ClassModel

// BindClasses binds a framework entry to the VM. Synchronous class methods
// share the calling script's budget, stack and cancellation.
func BindClasses(m ClassModel) HostSpec { return engine.BindClasses(m) }

// ClassRuntime executes a linked class plan for one instance. It owns script
// object validation, field addresses, cloning and group publication.
type ClassRuntime = engine.ClassRuntime

// ClassInstance is the live script side of a mounted project or work.
// Run invokes its entry. Fork attaches a child using the current state and
// reports whether the class supports cloning. FieldPtr returns a live address or nil.
type ClassInstance = host.ClassInstance

// FunctionPlan describes the static choices made when linking a function.
// Frame is "word" or "slot" when bound as an entry point. SlotReason names
// the first local blocker or the callee that propagated it. EntryGuard
// is "panic", "literal_host" or empty on unguarded frames. FastPath is
// the shortcut available to callers ("leaf", "guard", "scope", "host-leaf"
// or "setter"). When FastPath is empty, LeafReason explains why the leaf
// matcher declined the call. DirectHosts, HostChains and GuardCalls count
// rewrites. ReflectedHosts counts ordinary HOST instructions linked to
// reflection, including those rewritten to DirectHost. ReflectedSites lists
// their PCs and binding names. Callback and async adapters are excluded.
type FunctionPlan = engine.FunctionPlan

// PlanSnapshot is a JSON-ready static report for ixgo2 dump -plan.
// Functions are indexed by function ID in the published image. Host names
// the binding profile chosen by the caller.
type PlanSnapshot struct {
	ImageID   string
	Host      string
	Target    string // GOOS/GOARCH selected when compiling the image
	Functions []FunctionPlan
}

// SnapshotPlan captures the decisions made when loading a published image.
// Reload the actual bytes with the target host bindings first. Publishing
// selected entry points can both prune and renumber functions.
func SnapshotPlan(p *Program, host string) (*PlanSnapshot, error) {
	if p == nil || engine.CodeOf(p).ImageHeader[0] == 0 {
		return nil, errors.New("ixgo2: plan snapshot requires a program loaded from bytecode")
	}
	if host == "" {
		return nil, errors.New("ixgo2: missing plan host name")
	}
	return &PlanSnapshot{
		ImageID:   bytecode.ImageID(engine.CodeOf(p).ImageHeader[:]),
		Host:      host,
		Target:    engine.CodeOf(p).Target,
		Functions: p.ExplainPlan(),
	}, nil
}

// MarshalBytecode saves a compiled program without source or live instance
// state. It returns an error for unsupported host or runtime dependencies.
func MarshalBytecode(p *Program) ([]byte, error) { return image.Marshal(p, nil) }

// MarshalEntryPoints saves an application whose entry points are known at
// publication time. Include "main" for RunMain and each function the host
// may Bind by name. Initializers, dynamic methods, callbacks and functions
// referenced by retained code are included automatically. BindCallback keeps
// signatures used by their callback parameters, including nested signatures.
// Use MarshalBytecode to keep all functions and callback signatures.
func MarshalEntryPoints(p *Program, names ...string) ([]byte, error) {
	if err := requireEntryPoints(names); err != nil {
		return nil, err
	}
	return image.Marshal(p, names)
}

func requireEntryPoints(names []string) error {
	if len(names) == 0 {
		return errors.New("ixgo2: missing entry point")
	}
	return nil
}

// EntryRetention describes why a function was first selected for publication.
// Name is the qualified function name. OriginalID indexes the input program.
// Parent indexes the first referring function in the report or is -1 for a
// root. Reason identifies the root or edge, e.g. "entry", "receiver.method"
// or "instruction.call". MethodWrap marks a method wrapper. Instructions is
// the original instruction count, including return and unwind sequences.
type EntryRetention = image.EntryRetention

// ExplainEntryPoints reports the functions retained by [MarshalEntryPoints]
// in published ID order. The first reference wins when several paths reach
// the same function. The report is detached and does not run or encode code.
func ExplainEntryPoints(p *Program, names ...string) ([]EntryRetention, error) {
	if err := requireEntryPoints(names); err != nil {
		return nil, err
	}
	return image.ExplainEntryPoints(p, names)
}

// LoadBytecode links a trusted program produced by MarshalBytecode.
// It does not parse or compile source and does not run initializers. Call
// Program.New to create independent initialized instances.
func LoadBytecode(data []byte) (*Program, error) { return LoadOptions{}.LoadBytecode(data, nil) }

// LoadBytecode restores a program with the supplied host bindings.
func (opt LoadOptions) LoadBytecode(data []byte, bindings Bindings) (*Program, error) {
	return image.Load(data, engine.LoadOptions(opt), bindings)
}

// Template holds a private bytecode image for linking to different hosts.
// It can be shared by concurrent callers without retaining the original
// Program, its Go closures or any live instances.
type Template struct {
	image []byte
}

// NewTemplate captures p once. Supplying entry names restricts the image
// to those roots and their dependencies as in MarshalEntryPoints.
// Constants are part of the compiled code and cannot be rebound.
func NewTemplate(p *Program, entries ...string) (*Template, error) {
	if len(entries) == 0 {
		entries = nil // The image writer treats nil as an open-ended library.
	}
	data, err := image.Marshal(p, entries)
	if err != nil {
		return nil, err
	}
	return &Template{image: data}, nil
}

// Link resolves the image against a new host without running initializers.
// For callers sharing the same host, reuse the resulting Program with New.
func (t *Template) Link(opt LoadOptions, bindings Bindings) (*Program, error) {
	return opt.LoadBytecode(t.image, bindings)
}

// BytecodeImports returns the sorted external symbols needed by the image.
// It does not instantiate a program, link bindings or run initializers.
// Type registrations and optional optimization dependencies must be kept
// separately by a host that specializes its binding table.
func BytecodeImports(data []byte) ([]string, error) {
	req, err := image.Inspect(data)
	return req.Names(), err
}

// DebugInfo identifies the instruction and enclosing function declaration.
// PC is a virtual program counter. Native callbacks share a reserved PC
// outside script code. To observe initializers, call p.Instantiate, install
// hooks on the instance, then call i.RunInit.
type DebugInfo = engine.DebugInfo

// PanicInfo records a failed operation. A failed comma-ok assertion reports
// CommaOK and returns false. Unhandled marks a runtime fault or overridden
// panic leaving a script task at its entry declaration. A direct panic
// reports only its call site. SetUnhandledPanic reports the original fault.
// A hook may replace Value with a non-nil payload only at the faulting
// instruction. The replacement will be visible to recover.
type PanicInfo = engine.PanicInfo

// Program holds reusable bytecode and host bindings.
//
//	RunMain() (int, error)
//	RunMainWithConfig(config InstanceConfig) (int, error)
//	New() (*Instance, error)
//	NewWithConfig(config InstanceConfig) (*Instance, error)
//	Instantiate(config InstanceConfig) (*Instance, error)
//
// RunMain and RunMainWithConfig create fresh globals and run init and main.
// Both report os.Exit as an exit status, including during initialization.
// New and NewWithConfig return an initialized instance for repeated calls.
// Use Instantiate to install hooks before calling RunInit.
type Program = engine.Program

// Execution runs the same Code with a new instance on each call. RunMain,
// RunSession and [Instantiate] apply non-nil setup functions in order after
// Config and before package init. The VM does not retain these functions.
// Supplied host values, streams and callbacks remain shared.
//
// RunMain leaves callbacks live after main returns. RunSession aborts the
// instance on return, including a failed startup. Both return the status of
// an unrecovered os.Exit during init or main, or 2 and an error on failure.
// Use [Instantiate] for a typed project without calling main.
type Execution = engine.Execution

// Instantiate checks the factory entry before running init, then invokes the
// supplied typed adapter. An exit during init returns an *ExitError, even for
// status zero. Only a successful factory may retain live callbacks.
func Instantiate[T any](e Execution, entry string, factory func(*Instance) (T, error), setup ...func(*Instance)) (T, error) {
	if entry == "" || factory == nil {
		var zero T
		return zero, errors.New("ixgo2: missing factory entry or adapter")
	}
	return engine.Execute(&e, entry, false, factory, setup)
}

// InstanceConfig sets the host context, arguments, environment, streams and limits.
// Host is the value passed to [HostFuncWithContext] adapters. It is not copied.
// Stdin, Stdout and Stderr serve the script's os.File methods. By default
// reads return EOF and writes are discarded. The host owns these streams.
// Script Close affects only the corresponding stream in this instance.
// PrintToStdout routes built-in print and println and fmt.Print, Println
// and Printf to the instance's standard output, including during init.
// It overrides the writer in [PrintBindings] or [PrintAnyBindings], while
// preserving user-defined functions and the record formatting policy.
// By default these printers keep their program-level destinations.
type InstanceConfig = engine.InstanceConfig

// ExecutionStats holds optional scheduler counters for [Instance.SetExecutionStats].
// Slices counts completed scheduler slices and Units counts their budget cost.
// BudgetStops counts suspensions, including those renewed by a retained callback.
// Waits counts blocking context waits. CallbackYields counts scheduler hook calls.
// SliceTime includes ordinary host calls. WaitTime tracks context waits and
// CallbackYieldTime tracks yield hooks. Nested intervals belong to the innermost
// phase. Total sums these durations. SetTimingPaused excludes parked intervals.
type ExecutionStats = engine.ExecutionStats

// Instance owns the globals and scheduler for one run of a [Program].
//
//	CallOnce(name string, args ...Value) (Value, error)
//	Bind(name string) (*Func, error)
//	RunInit() error
//	RunMain() (int, error)
//	Abort()
//
// CallOnce cancels any suspension and returns the original error. Use
// Bind for repeated or resumable calls. RunMain skips initialization.
// Abort stops execution until RunInit, which runs initializers at most
// once. Use Program.New for fresh globals.
//
// Serialize access across handles except for Abort. Synchronous host
// callbacks can call another bound function on the same instance.
type Instance = engine.Instance

const DefaultBudget = engine.DefaultBudget

// DefaultMaxCallFrames limits each script task to 8192 frames by default.
// Set InstanceConfig.MaxCallFrames to a value from 1 through 32768 to override it.
// This does not change the independent register or instruction limits.
const DefaultMaxCallFrames = engine.DefaultMaxCallFrames

// DefaultMaxTasks bounds live tasks in each call group, including its root.
const DefaultMaxTasks = engine.DefaultMaxTasks

// ExitError reports a script's os.Exit call, including a zero or negative
// code. It terminates only the current invocation and skips all its defers.
type ExitError = engine.ExitError

// ErrGoexitDeadlock reports runtime.Goexit after all script defers have
// run. The interpreter has no other runnable script goroutine.
var ErrGoexitDeadlock = engine.ErrGoexitDeadlock

// Execution status returned by Func calls.
var (
	ErrYield      = engine.ErrYield
	ErrBudget     = engine.ErrBudget
	ErrWouldBlock = engine.ErrWouldBlock
	ErrBusy       = engine.ErrBusy
	ErrReleased   = engine.ErrReleased
	ErrIdle       = engine.ErrIdle
)

// Func is a reusable handle. Call and Resume each run up to Budget
// bytecodes, excluding host work. Overlapping operations return [ErrBusy].
//
//	Call(args ...Value) (Value, error)
//	Resume() (Value, error)
//	CallUntil(deadline time.Time, args ...Value) (Value, error)
//	ResumeUntil(deadline time.Time) (Value, error)
//	Cancel() error
//	Release() error
//
// CallUntil and ResumeUntil also return [ErrBudget] if the supplied deadline
// has passed before the next slice. An executing slice can overrun, including
// time spent in a host call. Each resume takes a fresh budget and deadline.
//
// [ErrYield], [ErrBudget] and [ErrWouldBlock] leave the call suspended.
// Finish or Cancel before Release to free parked hosts. On native targets,
// callbacks may run on a different OS thread. Serialize all handle use
// for one instance even when moving between threads.
type Func = engine.Func

// Type describes a script or Go type without exposing VM storage.
type Type = engine.Type

// FieldType looks up a struct field in a script or native type by index.
func FieldType(t Type, i int) (Type, bool) { return reflectx.FieldType(t, i) }

// Symbol identifies a declaration without retaining its Go type checker.
// Kind is token.CONST, token.TYPE, token.FUNC or token.VAR.
type Symbol = engine.Symbol

// ExecutionPosition reports a source line or the end of a script task.
// GoroutineID identifies a logical script task across suspensions. Nested
// synchronous calls share it, while interleaved tasks have distinct IDs.
// Sequence is monotonically increasing. Concurrent callbacks can arrive
// out of order, so ignore older events for the same GoroutineID.
type ExecutionPosition = trace.ExecutionPosition

// ExecutionOptions controls source observation. Filter runs before saving
// a frame. TrackStack snapshots accepted positions, innermost first.
// ReportRepeated includes successive instructions on the same source line.
type ExecutionOptions = trace.ExecutionOptions

// ExecutionTracker can be shared by independent programs and instances.
// Hooks run synchronously without the tracker lock.
type ExecutionTracker = trace.ExecutionTracker

// NewExecutionTracker creates a session. With no options it reports line
// changes and a final clear for each task that visited a source position.
// At most one set of options may be supplied.
func NewExecutionTracker(notify func(ExecutionPosition), options ...ExecutionOptions) *ExecutionTracker {
	return trace.New(notify, options...)
}
