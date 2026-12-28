package runtime

import (
	"io"
	"reflect"

	"github.com/joeykchen/ixgo2/internal/engine"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
)

// PrintBindings redirects built-in print/println and fmt.Print, Println
// and Printf, including during initialization. Formatted calls retain
// their byte count and write error. InstanceConfig.PrintToStdout takes
// precedence over this writer for one instance.
func PrintBindings(out io.Writer) Bindings { return engine.PrintBindings(out) }

// PrintAnyBindings also permits built-in print and println to render
// script records with scalar fields. The default bindings reject records.
func PrintAnyBindings(out io.Writer) Bindings { return engine.PrintAnyBindings(out) }

// Bindings exposes Go symbols and in-memory source packages to a script.
// Use the import path alone as the key for a SourcePackage. Use "pkg/path.Name"
// for imported symbols or "name" for symbols in the script package.
// A reflect.Type exposes a type alias. In reflective builds, registering
// an interface also exposes its supported methods on registered flat
// records that implement it. Other methods remain inaccessible.
// Pointers to built-in [Scalar] types bind mutable variables.
// Calls and instances share the storage explicitly supplied by the host.
// A concrete function with the same signature can implement or replace a
// package function, including calls through function values. Declarations
// without a body must resolve to a direct host function or an imported symbol.
//
// Direct any arguments and reflected functions may borrow scalar pointers,
// [][]T and map[K][]T for one synchronous call. Do not retain borrowed
// pointers, outer slices or maps. Mutations are written back on return or panic.
// Inner slices and supported channels share their native Go storage.
type Bindings = engine.Bindings

// RecordType binds a nonempty named Go struct under the qualified script
// type name. All fields must be exported, non-embedded scalars matching in order,
// name and underlying kind. The native and script names may differ.
func RecordType[T any]() any {
	return hostabi.ValueType{Type: reflect.TypeFor[T](), Record: true}
}

// WrappedType binds a named, opaque Go struct to a script type declared
// as struct{native any}. Register it under the qualified script type name.
// A nil pair stores the exact Go value. A non-nil pair converts between
// a Go value and the payload stored in its private field.
//
// Both WrappedType and RecordType can supply values to a script that uses
// only an interface. Import the declaring package, including by blank import
// if necessary. The compiler retains methods with matching signatures.
func WrappedType[T any](pack func(T) any, unpack func(any) T) any {
	t := reflect.TypeFor[T]()
	w := hostabi.ValueType{Type: t}
	if pack != nil {
		w.Pack = func(x any) any { return pack(x.(T)) }
	}
	if unpack != nil {
		w.Unpack = func(x any) any { return unpack(x) }
	}
	return w
}

// LinkBinding routes direct selectors to Default and linked aliases to Target.
// Both bindings must have the same type. An ordinary binding serves both.
// With Default omitted, Target implements only explicit //go:linkname
// declarations. The package must still be provided and imported. Use
// DirectFunc for script records and private method receivers.
type LinkBinding = engine.LinkBinding

// Yield binds a func() that suspends the current invocation. Resume continues
// at the instruction after the call, including when nested inside a helper.
type Yield = engine.Yield

// InstanceFunc is a typed native binding with a per-instance implementation.
// Copies share the same key. Distinct slots with the same signature are independent.
type InstanceFunc[Sig any] = engine.InstanceFunc[Sig]

// NewInstanceFunc creates a binding for a synchronous function with a direct
// native adapter. Put it in Bindings instead of the ordinary function. Set
// a different implementation on an instance before RunInit when needed.
func NewInstanceFunc[Sig any](fallback Sig) InstanceFunc[Sig] {
	return engine.NewInstanceFunc(fallback)
}

// Procedure exposes a custom void host function. Signature determines Go
// argument checking. Invoke receives the values in source order, with any
// variadic arguments expanded. A zero MaxArgs permits all valid arities.
// Use a concrete function binding for hot paths that do not need boxing.
type Procedure = engine.Procedure

// HostEffect describes the strongest guarantee made by a binding. The
// default is conservative. Effects never authorize replaying a call.
type HostEffect = engine.HostEffect

const EffectUnknown = engine.EffectUnknown
const EffectReadOnly = engine.EffectReadOnly
const EffectPure = engine.EffectPure
const EffectMutatesReceiver = engine.EffectMutatesReceiver

// EffectCallbackOnce promises that a synchronous adapter has exactly one
// callback parameter and invokes it at most once, on its own goroutine,
// without retaining it. Other host side effects are permitted. The VM may
// inline a bounded callback when the current budget covers the whole call.
const EffectCallbackOnce = engine.EffectCallbackOnce

// HostSpec binds a typed adapter. When Invoke is set, GoFunc supplies only
// the signature. Invoke always takes precedence, including after reload.
// Direct permits an omitted Invoke for a concrete GoFunc with a built-in
// scalar register adapter. Direct calls must be synchronous.
// EffectReadOnly additionally accepts synchronous map[K][]T inputs
// through [CallFrame.MapLen] and [HostMapRow]. Both K and T must be
// supported non-complex built-in scalars.
// Async permits CallFrame.Suspend and requires EffectUnknown.
// InvokeWithContext takes the place of Invoke for [HostFuncWithContext]
// and requires EffectUnknown and Direct false.
type HostSpec = engine.HostSpec

// HostFunc builds a static adapter for the function signature Sig.
// The default effect is unknown. A callback may reenter the script and
// must keep that default.
func HostFunc[Sig any](invoke HostInvoker) HostSpec {
	return hostSpec[Sig](invoke, false)
}

func hostSpec[Sig any](invoke HostInvoker, async bool) HostSpec {
	s := engine.HostFunc[Sig](invoke)
	s.Async = async
	return s
}

// HostFuncWithContext builds a static adapter that receives the current
// instance's [InstanceConfig.Host] value, or nil if none was supplied.
// Sig describes only the script arguments and results. The host owns the
// context and can give each instance of a shared program a different value.
// Set Async on the returned spec to allow [CallFrame.Suspend].
func HostFuncWithContext[Sig any](invoke func(host any, frame CallFrame)) HostSpec {
	var signature Sig
	return HostSpec{GoFunc: signature, InvokeWithContext: invoke}
}

// HostPredicate binds a synchronous predicate on two interface values.
// It reads both arguments as [CallFrame.Any], preserving script pointer
// identity, and writes the result as [CallFrame.SetBool]. In particular
// the binding does not borrow the native data behind a script pointer.
type HostPredicate = engine.HostPredicate

// HostScalar includes named types with a supported register representation.
type HostScalar = engine.HostScalar

// HostGetter reads one opaque argument with [CallFrame.Any] semantics
// and writes the result directly to a scalar register.
type HostGetter[R HostScalar] = engine.HostGetter[R]

// HostQuery also reads a scalar argument after the opaque receiver.
type HostQuery[A, R HostScalar] = engine.HostQuery[A, R]

type HostAction = engine.HostAction
type HostSetter[A HostScalar] = engine.HostSetter[A]

// BindTable binds a factory for an exported table of function fields.
// Declare the matching func() *T in the script. The factory runs only at
// the call site and works with ixgo2_noreflect.
func BindTable[T any](factory func() *T) any { return engine.StaticTable[T](factory) }

// BindCommand uses a resolver and a method expression for a synchronous
// func(any) command. The resolver sees the same value as CallFrame.Any.
// Keep the closure shared between methods with the same receiver shape.
//
//go:noinline
func BindCommand[T any](resolve func(any) T, fn func(T)) any {
	return engine.BindCommand(resolve, fn)
}

// BindGetter binds a receiver getter to the same shared resolver path as
// BindCommand. Named scalar results retain their native type and register ABI.
//
//go:noinline
func BindGetter[T any, R HostScalar](resolve func(any) T, fn func(T) R) any {
	return engine.BindGetter(resolve, fn)
}

// BindQuery binds a receiver method with one scalar argument and result.
// Named scalar types use their underlying script types.
//
//go:noinline
func BindQuery[T any, A, R HostScalar](resolve func(any) T, fn func(T, A) R) any {
	return engine.BindQuery(resolve, fn)
}

// BindCommandArg binds a command with one scalar argument as func(any, A).
// The receiver is resolved on every invocation, including after a reload.
//
//go:noinline
func BindCommandArg[T any, A HostScalar](resolve func(any) T, fn func(T, A)) any {
	return engine.BindCommandArg(resolve, fn)
}

// BindCommandAny binds a command with one opaque argument.
//
//go:noinline
func BindCommandAny[T any](resolve func(any) T, fn func(T, any)) any {
	return engine.BindCommandAny(resolve, fn)
}

// BindCommandArgAny binds a command with a scalar and an opaque argument.
//
//go:noinline
func BindCommandArgAny[T any, A HostScalar](resolve func(any) T, fn func(T, A, any)) any {
	return engine.BindCommandArgAny(resolve, fn)
}

// BindCommandAnyArg binds a command with an opaque and a scalar argument.
//
//go:noinline
func BindCommandAnyArg[T any, A HostScalar](resolve func(any) T, fn func(T, any, A)) any {
	return engine.BindCommandAnyArg(resolve, fn)
}

// BindCommand2Any binds a command with two opaque arguments.
//
//go:noinline
func BindCommand2Any[T any](resolve func(any) T, fn func(T, any, any)) any {
	return engine.BindCommand2Any(resolve, fn)
}

// BindCommand2 binds a command with two scalar arguments. The frame adapter
// keeps named scalar types on the generated path without a receiver closure.
func BindCommand2[T any, A0, A1 HostScalar](resolve func(any) T, fn func(T, A0, A1)) any {
	return engine.BindCommand2(resolve, fn)
}

// BindCommand3 binds a command with three scalar arguments. The frame adapter
// keeps named scalar types on the generated path without a receiver closure.
//
//go:noinline
func BindCommand3[T any, A0, A1, A2 HostScalar](resolve func(any) T, fn func(T, A0, A1, A2)) any {
	return engine.BindCommand3(resolve, fn)
}

// HostHandle binds func(any, any) any for the generated wrapper of T.
// Pass the script *T and native handle to attach, or a typed nil script
// pointer to find or create the wrapper. The result is the canonical
// script pointer in this instance. Passing nil for both arguments
// supplies the typed Go nil *T for a nil receiver.
func HostHandle[T any]() HostSpec { return engine.HostHandle((*T)(nil)) }

// HostAsync builds a static adapter that can suspend its script task.
// After calling f.Suspend(wait, finish), return from the adapter. A
// receive or close of wait runs finish on the same VM stack with the
// original arguments and results. A nil finish simply resumes the script.
// Cancellation drops pending work without calling finish. A nil wait
// blocks until cancellation. Never retain the borrowed frame.
func HostAsync[Sig any](invoke HostInvoker) HostSpec {
	return hostSpec[Sig](invoke, true)
}

// HostInvoker borrows argument and result registers for one invocation.
// Argument slots are read-only and may be shared across instances. Only
// results can be written. Do not retain the frame. Slices and maps follow
// normal Go aliasing rules.
type HostInvoker = engine.HostInvoker

// HostCallSite describes one call. Two arguments can occupy nonadjacent
// registers. Larger argument lists and all result lists are contiguous.
type HostCallSite = engine.HostCallSite

// CallFrame indexes arguments and results separately, starting at zero.
// A variadic tail is one slice, nil when called without trailing arguments.
// Callback reenters the caller synchronously. Action and Condition return
// typed func() and func() bool callbacks. BindCallback captures a
// separate [Func] for later Call, Resume and Cancel on the same instance.
type CallFrame = engine.CallFrame

func HostSlice[T any](f CallFrame, i int) []T                      { return engine.HostSlice[T](f, i) }
func SetHostSlice[T any](f CallFrame, i int, v []T)                { engine.SetHostSlice[T](f, i, v) }
func HostMap[K MapScalar, V any](f CallFrame, i int) map[K]V       { return engine.HostMap[K, V](f, i) }
func SetHostMap[K MapScalar, V any](f CallFrame, i int, v map[K]V) { engine.SetHostMap[K, V](f, i, v) }

// HostMapRow reads one row from a map[K][]T input of an EffectReadOnly
// static adapter. The row is copied, so the host may retain or modify it.
// The bool distinguishes missing keys from keys mapped to a nil slice.
// Use CallFrame.MapLen to read the size without copying any rows.
func HostMapRow[K, T Scalar](f CallFrame, i int, key K) ([]T, bool) {
	return engine.HostMapRow[K, T](f, i, key)
}

// SliceValue wraps an ordinary scalar slice or []any without copying it.
func SliceValue[T any](v []T) Value { return engine.SliceValue[T](v) }

// ArrayValue copies the elements of a scalar array argument into a script
// array of the same length. Pass a[:] for an array a.
func ArrayValue[T any](elements []T) Value { return engine.ArrayValue[T](elements) }

// CallbackOwner restores an attached script pointer when a native handle
// comes back as an any result or an any argument to a HostCallback.
// IXGoScriptObject must be safe for nil receivers and return nil if detached.
// Pointers from another instance and explicit inputs to Func.Call leave the
// native handle intact.
type CallbackOwner = engine.CallbackOwner

// HostCallback is a script function bound to its captured environment.
// It can be retained after Invoke returns. Arguments and results follow
// the declared signature, with a single slice for a variadic tail.
// Pass scalar pointers with Pointer and flat struct arguments with Record.
// Read a struct result through Value.Interface and a function through Value.Func.
type HostCallback = engine.HostCallback

// HostListener adapts a non-variadic script func(T) callback. The supplied
// converter, such as String or Any, must return a Value matching T. Like
// CallFrame.Action, the listener can be retained and preserves nil functions.
func HostListener[A any](f CallFrame, i int, box func(A) Value) func(A) {
	return engine.HostListener(f, i, box)
}

// HostListener2 adapts a non-variadic script func(T, U) callback with a
// converter for each argument. It has the same lifetime as [HostListener].
func HostListener2[A, B any](f CallFrame, i int, first func(A) Value, second func(B) Value) func(A, B) {
	return engine.HostListener2(f, i, first, second)
}

// MapValue shares a scalar or scalar-to-any map with a script, preserving nil and mutations.
func MapValue[K MapScalar, V any](m map[K]V) Value { return engine.MapValue[K, V](m) }

// MapFromValue returns the live shared map. Value.Interface returns a
// snapshot instead. The key and element types must match the script map.
func MapFromValue[K MapScalar, V any](v Value) map[K]V { return engine.MapFromValue[K, V](v) }

// MethodCallback binds a script declaration func(any) to a host that
// accepts an exported method of the dynamic script value. Invoke receives
// nil if the value lacks Name with signature func(). Synchronous calls
// run on the script's current stack and share its remaining budget.
// A callback retained past Invoke starts a new bounded invocation.
type MethodCallback = engine.MethodCallback

// Await implements a script declaration func(). The host starts the work
// once and returns immediately. The caller waits for a signal or channel
// close, allowing other script goroutines to run. A nil channel never fires.
func Await(start func() <-chan struct{}) HostSpec {
	if start == nil {
		return HostSpec{}
	}
	return hostSpec[func()](func(f CallFrame) { f.Suspend(start(), nil) }, true)
}

// NativeValue reads an any argument for a synchronous encoder. For script
// values with methods, adapt may supply an alternative representation. The
// original handle can be passed to a script callback via Any. No write-back
// is performed. Native slices and maps must be treated as read-only.
func NativeValue(x any, adapt func(any) (any, bool, error)) (any, error) {
	return engine.NativeValue(x, adapt)
}

// NativeStruct returns a Go type for decoding data into the script struct
// carried by sample, and a function that boxes a value of exactly that Go
// type for the same script instance. It does not retain the sample's data.
// Only exported fields and their tags are projected. Private fields start
// at zero. Embedded fields and recursive layouts are unsupported. The
// optional named function can supply a type with the same underlying struct
// for each named script struct, or return nil to use the anonymous type.
// Native Go structs pass through unchanged. A non-struct yields nil results.
func NativeStruct(sample any, named func(path, name string, underlying reflect.Type) reflect.Type) (reflect.Type, func(any) any, error) {
	return engine.NativeStruct(sample, named)
}

// AnyObserver receives the current value of a watched field and later
// assignments. Store runs synchronously and must not reenter the instance.
type AnyObserver = engine.AnyObserver

// ValueGetter binds a value receiver with no additional arguments and one
// result. Pass the matching CallFrame setter as put. The native signature
// is func(any) R. A nil receiver supplies the zero value of T.
func ValueGetter[T, R any](get func(T) R, put func(CallFrame, int, R)) any {
	return engine.ValueGetter(get, put)
}

// ValueQuery binds a value receiver as func(any, A) R. A nil receiver
// supplies the zero value of T. A query may modify shared storage.
func ValueQuery[T, A, R any](fn func(T, A) R) any { return engine.ValueQuery(fn) }

// ValueUpdate binds a value transformation with the native signature
// func(any, A) any. A nil receiver denotes the zero value of T. Assign the
// returned value to commit the new receiver. As with a Go assignment, the
// copy is shallow and references can still share their underlying storage.
func ValueUpdate[T, A any](op func(T, A) T) any { return engine.ValueUpdate(op) }

// WatchValue returns a stable, read-only mirror of a script *any field.
// The mirror holds the zero value when the field does not contain a T.
// Repeated calls for the same field and type return the same address.
// Unsupported arguments, a shared scalar, or an incompatible observer
// return nil. The host must serialize reads with the script instance.
func WatchValue[T any](f CallFrame, i int) *T { return engine.WatchValue[T](f, i) }

// ValuePointer shares a script *any field with a native *T. The first call
// installs typed storage, reusing a WatchValue mirror when present. Copies
// of the enclosing script value get independent storage. The host may keep
// the address but must serialize access with the instance. A nil argument
// returns nil. Other arguments must be stable, exclusively typed fields.
//
// Unpack and pack convert the script representation to and from T. A nil
// pack stores T directly. Both conversions must be safe during field access.
func ValuePointer[T any](f CallFrame, i int, unpack func(any) T, pack func(T) any) *T {
	return engine.ValuePointer[T](f, i, unpack, pack)
}

// DirectFunc implements a declared script function. Unlike a Go function
// binding it can accept script-local records without exporting their layout
// as a Go type. Only pointer arguments may be changed. Return Value{} for
// a function with no result or a nil record pointer. A variadic tail
// arrives as a single slice argument, including a nil slice for no values.
type DirectFunc = engine.DirectFunc

// Record supplies a struct value for HostCallback arguments, DirectFunc
// results and Instance.Named.
// The declared return type determines whether to allocate a fresh pointer.
// Supply the fields in declaration order, using their underlying Go types.
func Record(fields ...Value) Value { return engine.Record(fields...) }

// FunctionCall borrows the active frame for the duration of one DirectFunc.
// Fields are numbered in declaration order. Scalars use underlying Go types.
// Arg(i).Interface() also accepts reflect.Type and go/constant.Value inputs.
// A script-local type descriptor implements Type.
type FunctionCall = engine.FunctionCall

// DirectMethod binds an ordinary source-package method call to a native
// implementation. Use path.T.M for values and path.(*T).M for pointers.
// Bindings, contracts and scoped exits use the same literal key.
// Register on the declaring type. Ordinary calls through embedding use the
// same adapter. Method values, go and defer use the original method body
// when present. A bodyless declaration requires its own receiver binding.
// Bindings cover exported methods with scalar, slice or channel parameters
// and at most one such result. Receiver fields must be exported, except
// for an optional private handle in field zero. Return Value{} for void.
type DirectMethod = engine.DirectMethod

// MethodCall is valid only during a DirectMethod callback. Receivers and
// parameters use their underlying Go types. Record fields are indexed by
// declaration order. Only pointer receivers may be mutated.
type MethodCall = engine.MethodCall

// LoadOptions configures the host side of a bytecode link. The zero value
// uses the supplied bindings and leaves scoped exits disabled.
type LoadOptions engine.LoadOptions

// NativeHandle declares a handle type under the binding
// key "path.Type". By default its first field is a private native value.
// Embed selects a local embedded handle instead. Fields adds scalar or local
// handle fields. Each method passes XgoNative() as its first adapter argument.
// Access selects generated accessors. Leave it zero to supply custom methods,
// for example when attachment must preserve identity across host calls.
type NativeHandle = hostabi.NativeHandle

// NativeAccess selects the storage contract of a [NativeHandle].
type NativeAccess = hostabi.NativeAccess

const (
	// OptionalHandle supplies XgoAttach(any) and a nil-safe XgoNative() any.
	OptionalHandle = hostabi.OptionalHandle
	// ManagedHandle reads its own or an embedded handle. A nil receiver
	// panics. If Init or Fields is set, XgoAttach updates the handle, shares
	// it with each handle field, and takes one extra argument per scalar
	// field in declaration order. An optional Init names a local function
	// called without arguments on first unbound read. A handle with neither
	// Init nor Fields provides a read-only view.
	ManagedHandle = hostabi.ManagedHandle
)

// NativeMethodSet binds each method M to Prefix+M in the same package.
// Several native interfaces can contribute to one handle. An optional Interface
// also exposes just this set through a local interface, which a script
// declaration may embed. Listing XgoNative in Names explicitly grants
// the getter to that interface without registering another adapter.
// Inputs optionally projects an any parameter to a
// local [NativeRecord] such as "Point" or "*Options", matching its receiver.
// Inputs can also refer to a projected interface, including Interface itself.
// Direct interface parameters use Unwrap, which must handle nil interfaces.
// On a function parameter, the interface instead replaces each top-level
// any input of the callback. The VM checks non-nil objects on every call.
// Positions exclude the receiver. Empty and omitted positions keep the
// adapter type. Unwrap names a local func(any) any applied to remaining
// opaque arguments after the receiver is resolved. Result wraps a single
// any result as the payload of a local [NativeValueType].
type NativeMethodSet = hostabi.NativeMethodSet

// NativeRecord declares a flat script struct and XgoNative() any. Pack names
// a local adapter with one scalar parameter per field and a single any result.
// Pointer gives XgoNative a pointer receiver that preserves nil. Bind attaches
// an optional [RecordType] used by a player when boxing script records.
type NativeRecord = hostabi.NativeRecord

// NativeValueType declares methods on a [WrappedType]. Bind adds the
// declarations to a compiler binding. The player only needs the original
// wrapped type and the reachable host adapters.
type NativeValueType = hostabi.NativeValue

// NativeMethod describes a method backed by Prefix + Name. Pointer selects
// a pointer receiver. Writeback commits the last private result to its
// receiver. Result wraps a single opaque result in a local native value.
// Unwrap names a local func(any) any applied to opaque arguments.
// Listing XgoNative grants the value getter explicitly. Its adapter must
// be func(any) any and all other method options must be zero.
type NativeMethod = hostabi.NativeMethod

// NativeField is a storage field of a NativeHandle. On a managed handle,
// View optionally names a local func(any) any that projects the owner's
// handle onto this field when several services share the same interface.
type NativeField = hostabi.NativeField

// SourcePackage supplies Go files for a single import path in Bindings.
// Files are compiled only if reachable from the root package. Imported
// declarations and initializers share its instruction budget and instance.
// Static packages can be extended with new symbols. Within an extension,
// importing the same path selects the original host declarations.
type SourcePackage = engine.SourcePackage

// SourceFingerprint can replace a SourcePackage at the same import path
// in runtime-only Bindings. It identifies the host's expected source for
// DefaultScopedExits, without carrying the files into the executable.
// Generate it from trusted sources, never from the image being loaded.
type SourceFingerprint = engine.SourceFingerprint

// ScopedExit authorizes eliding Scope(func(){ Exit(receiver, Code) }) when
// the receiver is non-nil and the entire scoped call has no observable effect.
// Scope names a SourcePackage function taking func(), or a host function
// supplied by Invoke. Rules sharing a Scope must use the same Invoke
// function value (nil for script scopes) and distinct Exit names.
// Supply exactly one default binding for Exit:
//   - Method is a pointer receiver DirectMethod taking one int.
//   - Host is a HostSpec for func(any, int), optionally guarded by Valid.
//
// Unconditional guarantees that Exit never returns to the callback for this
// code, making any following statements unreachable. Explicit bindings for
// either name disable elision unless matched by DefaultScopedExits.
// A hit costs one call instruction plus argument evaluation. Loading
// bytecode requires a fresh opt-in.
type ScopedExit = engine.ScopedExit

// DefaultScopedExits builds rules for implementations already in bindings.
// Omit Invoke, Method and Host. Dependencies name other host functions the
// contract relies on, such as a recovery predicate. Replacing a dependency,
// changing a source package or patching it disables the group. Replacing a
// scope or exit disables just its rules. No bindings are added or removed.
// Loading a script scope requires a matching default rule from compilation
// and a fresh opt-in from the host. Runtime-only bindings may substitute a
// SourceFingerprint for each SourcePackage. A fingerprint-only package
// may omit bindings for exits that are unreachable from this image.
func DefaultScopedExits(bindings Bindings, dependencies []string, rules ...ScopedExit) []ScopedExit {
	return engine.DefaultScopedExits(bindings, dependencies, rules...)
}

// MapScalar is a supported native map key.
type MapScalar = engine.MapScalar
