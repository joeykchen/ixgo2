package engine

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// HostCallSite describes one call. Two arguments can occupy nonadjacent
// registers. Larger argument lists and all result lists are contiguous.
type HostCallSite struct {
	ArgBase, ArgCount, Second uint16
	ResBase, ResCount         uint16
	Variadic                  bool
	Effect                    HostEffect
}

func (s HostCallSite) at(d, x, y Reg) HostCallSite {
	s.ArgBase, s.Second, s.ResBase = x, y, d
	return s
}

func hostSite(p *hostLayout, effect HostEffect) HostCallSite {
	return HostCallSite{ArgCount: Reg(len(p.In)), ResCount: Reg(len(p.Out)), Variadic: p.Type.IsVariadic(), Effect: effect}
}

// CallFrame indexes arguments and results separately, starting at zero.
// A variadic tail is one slice, nil when called without trailing arguments.
type CallFrame struct {
	regs     []Slot
	site     HostCallSite
	layout   *hostLayout
	callback *hostReentry
	instance *Instance
}

func (f CallFrame) Site() HostCallSite { return f.site }

// Instance returns the VM instance executing this host call. It is nil for
// synthetic frames used by tests and for adapters invoked outside a running
// instance. Generated lifecycle adapters use it to reach per-instance class
// state without a framework-specific global.
func (f CallFrame) Instance() *Instance { return f.instance }

func hostIndex(i, count int, message string) int {
	if uint(i) >= uint(count) {
		panic(message)
	}
	return i
}

func (f CallFrame) arg(i int) *Slot {
	i = hostIndex(i, int(f.site.ArgCount), "ixgo2: host argument out of range")
	if i == 1 && f.site.ArgCount == 2 {
		return &f.regs[f.site.Second]
	}
	return &f.regs[int(f.site.ArgBase)+i]
}

func (f CallFrame) res(i int) *Slot {
	i = hostIndex(i, int(f.site.ResCount), "ixgo2: host result out of range")
	if f.callback != nil && f.callback.results != nil {
		return &f.callback.results[i]
	}
	return &f.regs[int(f.site.ResBase)+i]
}

func (f CallFrame) put(i int, v Slot) {
	*f.res(i) = v
}

// Int carries the bits of every supported signed or unsigned integer.
func (f CallFrame) Int(i int) int               { return f.arg(i).I }
func (f CallFrame) Float64(i int) float64       { return f.arg(i).Float() }
func (f CallFrame) Complex128(i int) complex128 { return f.arg(i).Complex() }
func (f CallFrame) Bool(i int) bool             { return f.arg(i).Bool() }
func (f CallFrame) String(i int) string         { return f.arg(i).Text() }
func (f CallFrame) Any(i int) any               { return hostAny(f.arg(i)) }

//go:noinline
func hostAnySlow(arg *Slot) any {
	return Value{*arg, AnyKind}.Interface()
}

func hostAny(arg *Slot) any {
	// Ordinary interface payloads already have their host representation.
	switch arg.X.(type) {
	case *NativeBinding, *scriptBox:
		return hostAnySlow(arg)
	case scriptMap:
		// A read-only adapter must never receive the private map or its rows.
		panic("ixgo2: use MapLen or HostMapRow for a map of slices")
	}
	return arg.X
}

func (f CallFrame) Error(i int) error {
	if x := f.arg(i).X; x != nil {
		return x.(error)
	}
	return nil
}

func (f CallFrame) SetInt(i int, v int)               { f.put(i, vm.Integer(v)) }
func (f CallFrame) SetFloat64(i int, v float64)       { f.put(i, vm.Number(v)) }
func (f CallFrame) SetBool(i int, v bool)             { f.put(i, vm.Boolean(v)) }
func (f CallFrame) SetString(i int, v string)         { f.put(i, vm.Str(v)) }
func (f CallFrame) SetComplex128(i int, v complex128) { f.put(i, vm.Complex(v)) }
func (f CallFrame) SetError(i int, v error)           { f.SetAny(i, v) }
func (f CallFrame) SetAny(i int, v any)               { f.put(i, Slot{X: v}) }

func HostSlice[T any](f CallFrame, i int) []T {
	if x := f.arg(i).X; x != nil {
		return x.([]T)
	}
	return nil
}

func SetHostSlice[T any](f CallFrame, i int, v []T) { f.SetAny(i, v) }

// MapLen reads a map argument without materializing its entries.
func (f CallFrame) MapLen(i int) int {
	arg := f.arg(i)
	if !f.layout.In[i].IsMap() {
		panic("ixgo2: expected map argument")
	}
	return mapLength(*arg)
}

func HostMapRow[K, T Scalar](f CallFrame, i int, key K) ([]T, bool) {
	arg := f.arg(i)
	if f.site.Effect != EffectReadOnly || f.layout.Type.In(i) != reflect.TypeFor[map[K][]T]() {
		panic("ixgo2: expected a matching read-only map argument")
	}
	// Accepted maps have scalar keys and unboxed native slice values.
	// Detach before returning so an alias never needs a write-back phase.
	row, ok := entries(arg.X)[key]
	return slices.Clone(sliceOf[T](row.X)), ok
}

func HostMap[K MapScalar, V any](f CallFrame, i int) map[K]V {
	return storage.MapEntries[K, V](f.arg(i).X)
}

func SetHostMap[K MapScalar, V any](f CallFrame, i int, v map[K]V) {
	dst := f.res(i)
	*dst = storage.MapSlot(int(f.layout.Out[i]), v)
}

// SliceValue wraps an ordinary scalar slice or []any without copying it.
func SliceValue[T any](v []T) Value {
	t := reflect.TypeFor[T]()
	if t == reflect.TypeFor[any]() {
		return Value{Slot{X: v}, AnySlice}
	}
	if !hostabi.Scalar(t) {
		panic("ixgo2: unsupported host slice element " + t.String())
	}
	return Value{Slot{X: v}, hostScalar(t).ArrayOps().Slice}
}

// ArrayValue copies the elements of a scalar array argument into a script
// array of the same length. Pass a[:] for an array a.
func ArrayValue[T any](elements []T) Value {
	elem := reflect.TypeFor[T]()
	length := int64(len(elements))
	if !hostabi.Scalar(elem) || !hostArrayFits(elem, length) {
		panic("ixgo2: invalid host array type or length")
	}
	return Value{Slot{X: slices.Clone(elements)}, ArrayOf(hostScalar(elem), length)}
}

func hostMapKind[K MapScalar, V any]() Kind {
	t := reflect.TypeFor[V]()
	if !hostabi.SharedValue(t) {
		panic("ixgo2: unsupported host map value " + t.String())
	}
	elem := AnyKind
	if t != reflect.TypeFor[any]() {
		elem = hostScalar(t)
	}
	return hostScalar(reflect.TypeFor[K]())<<8 | elem
}

// MapValue shares a scalar or scalar-to-any map with a script, preserving nil and mutations.
func MapValue[K MapScalar, V any](m map[K]V) Value {
	k := hostMapKind[K, V]()
	return Value{storage.MapSlot(int(k), m), k}
}

// MapFromValue returns the live shared map. Value.Interface returns a
// snapshot instead. The key and element types must match the script map.
func MapFromValue[K MapScalar, V any](v Value) map[K]V {
	v.check(hostMapKind[K, V]())
	return storage.MapEntries[K, V](v.slot.X)
}

// WithNative lends a Go representation of an any argument to a synchronous
// codec. Pointers are written back when the call ends. For opaque handles,
// retained identities and script callbacks use Any instead.
func (f CallFrame) WithNative(i int, use func(any) error) error {
	args := [...]any{f.Any(i)}
	return withNative(args[:], func() error { return use(args[0]) })
}

// WithNativeArgs lends a []any or variadic tail as one argument list.
// Repeated pointers and record fields share their temporary storage.
func (f CallFrame) WithNativeArgs(i int, use func([]any) error) error {
	src := HostSlice[any](f, i)
	if src == nil {
		return use(nil)
	}
	args := make([]any, len(src))
	for j, x := range src {
		args[j] = hostAny(&Slot{X: x})
	}
	return withNative(args, func() error { return use(args) })
}

type HostCallback func(...Value) []Value

func (f CallFrame) callbackArg(i int) (*hostLayout, *Closure) {
	p := f.layout.Callbacks[i]
	if p == nil {
		panic("ixgo2: expected a callback parameter")
	}
	return p, callbackTarget(*f.arg(i))
}

// A call with only nil callbacks can run without a callback session.
func typedCallback[F any](f CallFrame, i int) (callbackInvoker, *Closure) {
	p, cl := f.callbackArg(i)
	if p.Type != reflect.TypeFor[F]() {
		panic("ixgo2: callback signature mismatch")
	}
	if cl == nil {
		return callbackInvoker{}, nil
	}
	return f.callback.invoke, cl
}

// Action returns a func() callback or nil for a typed nil function.
// Like Callback, the result can be retained after the host call returns.
func (f CallFrame) Action(i int) func() {
	invoke, cl := typedCallback[func()](f, i)
	return invoke.action(cl)
}

// Condition returns a func() bool callback with the same lifetime as Action.
func (f CallFrame) Condition(i int) func() bool {
	invoke, cl := typedCallback[func() bool](f, i)
	return scalarCallback(invoke, cl, Slot.Bool)
}

func (f CallFrame) listener(i, n int) (*hostLayout, *Closure) {
	p, cl := f.callbackArg(i)
	if len(p.In) != n || len(p.Out) != 0 || p.Type.IsVariadic() {
		panic("ixgo2: callback signature mismatch")
	}
	return p, cl
}

// The VM copies the arguments before running the callback. Reuse this private
// window even on reentry and drop references on both normal and panic exits.
func HostListener[A any](f CallFrame, i int, box func(A) Value) func(A) {
	p, cl := f.listener(i, 1)
	if cl == nil {
		return nil
	}
	invoke := f.callback.invoke
	var args [1]Slot
	return func(a A) {
		args[0] = invoke.argument(p, 0, box(a))
		defer clear(args[:])
		invoke.call(cl, args[:])
	}
}

func HostListener2[A, B any](f CallFrame, i int, first func(A) Value, second func(B) Value) func(A, B) {
	p, cl := f.listener(i, 2)
	if cl == nil {
		return nil
	}
	invoke := f.callback.invoke
	var args [2]Slot
	return func(a A, b B) {
		x, y := first(a), second(b)
		args[0], args[1] = invoke.argument(p, 0, x), invoke.argument(p, 1, y)
		defer clear(args[:])
		invoke.call(cl, args[:])
	}
}

// BindCallback returns an independent, resumable handle for a script
// callback, or nil for a nil callback. The caller owns this handle.
// Use it after the registration call returns. For synchronous calls
// sharing the current script stack and budget use Callback instead.
func (f CallFrame) BindCallback(i int) (*Func, error) {
	_, cl := f.callbackArg(i)
	if cl == nil {
		return nil, nil
	}
	v, err := f.callback.invoke.instance.expose(Slot{X: cl}, Callable)
	if err != nil {
		return nil, err
	}
	return v.Func(), nil
}

// Callback returns nil for a typed nil function. Capture only the closure,
// never the caller's borrowed frame.
func (f CallFrame) Callback(i int) HostCallback {
	p, cl := f.callbackArg(i)
	if cl == nil {
		return nil
	}
	invoke := f.callback.invoke
	return func(args ...Value) []Value {
		if len(args) != len(p.In) {
			panic("ixgo2: callback argument count mismatch")
		}
		regs := make([]Slot, len(args))
		for j, v := range args {
			regs[j] = invoke.argument(p, j, v)
		}
		values := invoke.call(cl, regs)
		out := make([]Value, len(p.Out))
		for j := range out {
			out[j] = invoke.result(p, j, values[j])
		}
		return out
	}
}

func (invoke callbackInvoker) argument(p *hostLayout, j int, v Value) Slot {
	k := p.In[j]
	switch k {
	case PointerKind:
		want := p.Type.In(j)
		if v.k != HostPointer || reflect.TypeOf(v.slot.X) != want {
			panic(fmt.Sprintf("ixgo2: callback argument %d: expected %s, got %s", j+1, want, v.Type()))
		}
	case Structure:
		return DirectParam{Fields: p.Fields[j]}.makeRecord(v)
	default:
		v.check(k)
	}
	return invoke.input(k, v)
}

// CallbackOwner exposes the script identity already held by a native object.
type CallbackOwner interface {
	IXGoScriptObject() any
}

// Restore an attached script pointer only on the way back from the host.
// Explicit inputs such as an initial constructor handle stay native.
func (i *Instance) restoreOwner(s *Slot) {
	if owner, ok := s.X.(CallbackOwner); ok {
		box, _ := owner.IXGoScriptObject().(*scriptBox)
		if box.initialized() && box.owner == i && box.typ.Kind == PointerKind {
			s.X = box
		}
	}
}

func (i *Instance) restoreOwners(dst []Slot, kinds []Kind) {
	for j, k := range kinds {
		if k == AnyKind {
			i.restoreOwner(&dst[j])
		}
	}
}

func (invoke callbackInvoker) input(kind Kind, v Value) Slot {
	if kind == AnyKind {
		invoke.instance.restoreOwner(&v.slot)
	}
	return invoke.instance.inputSlot(v)
}

func (invoke callbackInvoker) result(p *hostLayout, j int, raw Slot) Value {
	switch k := p.Out[j]; k {
	case Structure:
		return Any(recordValue(raw, p.Type.Out(j)).Interface())
	case Callable:
		v, err := invoke.instance.expose(raw, k)
		if err != nil {
			panic(err)
		}
		return v
	default:
		return Value{raw, k}
	}
}

// The parked host exchanges results with the interpreter through its
// session. An intervening callback can move the underlying register stack.
type hostReentry struct {
	invoke         callbackInvoker
	results        []Slot
	async, pending bool
	wait           <-chan struct{}
	finish         HostInvoker
}

// Suspend registers a continuation, then the adapter returns normally.
// The VM waits on the host channel after the current invocation finishes.
func (f CallFrame) Suspend(wait <-chan struct{}, finish HostInvoker) {
	if f.callback == nil || !f.callback.async {
		panic("ixgo2: Suspend requires an async host binding")
	}
	if f.callback.pending {
		panic("ixgo2: host call already suspended")
	}
	f.callback.pending, f.callback.wait, f.callback.finish = true, wait, finish
}

func (s *hostReentry) resume() HostInvoker {
	fn := s.finish
	s.pending, s.wait, s.finish = false, nil, nil
	return fn
}
