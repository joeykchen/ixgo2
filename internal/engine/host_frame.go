package engine

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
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
}

func (f CallFrame) Site() HostCallSite { return f.site }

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
func (f CallFrame) Float64(i int) float64       { return f.arg(i).F }
func (f CallFrame) Complex128(i int) complex128 { return readComplex(f.arg(i)) }
func (f CallFrame) Bool(i int) bool             { return f.arg(i).B }
func (f CallFrame) String(i int) string         { return f.arg(i).Text }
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
	}
	return arg.X
}

func (f CallFrame) Error(i int) error {
	if x := f.arg(i).X; x != nil {
		return x.(error)
	}
	return nil
}

func (f CallFrame) SetInt(i int, v int)               { f.setScalar(i, Slot{I: v}) }
func (f CallFrame) SetFloat64(i int, v float64)       { f.setScalar(i, Slot{F: v}) }
func (f CallFrame) SetBool(i int, v bool)             { f.setScalar(i, Slot{B: v}) }
func (f CallFrame) SetString(i int, v string)         { f.setScalar(i, Slot{Text: v}) }
func (f CallFrame) SetComplex128(i int, v complex128) { f.put(i, ComplexSlot(v)) }
func (f CallFrame) SetError(i int, v error)           { f.put(i, Slot{X: v}) }

// A scalar result never carries an interface payload. Only overwrite
// reference fields when clearing stale data or returning nonempty text.
func (f CallFrame) setScalar(i int, v Slot) {
	d := f.res(i)
	if d.X == nil && d.Text == "" && v.Text == "" {
		d.I, d.F, d.B, d.Kind = v.I, v.F, v.B, v.Kind
		return
	}
	*d = v
}

func (f CallFrame) SetAny(i int, v any) {
	d := f.res(i)
	if d.Text == "" {
		d.I, d.F, d.B, d.Kind, d.X = 0, 0, false, 0, v
		return
	}
	*d = Slot{X: v}
}

func HostSlice[T any](f CallFrame, i int) []T {
	if x := f.arg(i).X; x != nil {
		return x.([]T)
	}
	return nil
}

func SetHostSlice[T any](f CallFrame, i int, v []T) { f.put(i, Slot{X: v}) }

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
	k, ok := hostSliceKind(t)
	if !ok {
		panic("ixgo2: unsupported host slice element " + t.String())
	}
	return Value{Slot{X: v}, k}
}

func hostSliceKind(t reflect.Type) (Kind, bool) {
	if t == reflect.TypeFor[any]() {
		return AnySlice, true
	}
	if !hostabi.Scalar(t) || int(t.Kind()) >= len(storedArrays) {
		return Void, false
	}
	if ops := storedArrays[t.Kind()]; ops != nil && ops.elem == t {
		return ops.Slice, true
	}
	return Void, false
}

// ArrayValue copies the elements of a scalar array argument into a script
// array of the same length. Pass a[:] for an array a.
func ArrayValue[T any](elements []T) Value {
	elem := reflect.TypeFor[T]()
	length := int64(len(elements))
	if !hostabi.Scalar(elem) || !hostArrayFits(elem, length) {
		panic("ixgo2: invalid host array type or length")
	}
	k, ok := hostSliceKind(elem)
	if !ok {
		panic("ixgo2: unsupported host slice element " + elem.String())
	}
	k = k.Sequence().Elem
	return Value{Slot{X: slices.Clone(elements)}, ArrayOf(k, length)}
}

func hostMapKind[K MapScalar, V any]() Kind {
	key := hostScalar(reflect.TypeFor[K]())
	vt := reflect.TypeFor[V]()
	value, ok := hostMapValueKind(vt)
	if !ok {
		panic("ixgo2: unsupported host map value " + vt.String())
	}
	return key<<8 | value
}

func hostMapValueKind(t reflect.Type) (Kind, bool) {
	if t == reflect.TypeFor[any]() {
		return AnyKind, true
	}
	if hostabi.Shared(t) {
		return hostScalar(t), true
	}
	return Void, false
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
	var call nativeValues
	args := [...]reflect.Value{reflectAny(f.Any(i))}
	if err := call.prepare(args[:], nil); err != nil {
		return err
	}
	defer call.commit()
	return use(args[0].Interface())
}

// WithNativeArgs lends a []any or variadic tail as one argument list.
// Repeated pointers and record fields share their temporary storage.
func (f CallFrame) WithNativeArgs(i int, use func([]any) error) error {
	var n nativeValues
	args, err := n.arguments(HostSlice[any](f, i))
	if err != nil {
		return err
	}
	defer n.commit()
	return use(args)
}

type HostCallback func(...Value) []Value

func (f CallFrame) callbackArg(i int) (*hostLayout, *Closure) {
	p := f.layout.Callbacks[i]
	if p == nil {
		panic("ixgo2: expected a callback parameter")
	}
	return p, callbackTarget(*f.arg(i))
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
	switch k := p.In[j]; k {
	case PointerKind:
		want := p.Type.In(j)
		if !v.isPointer(want) {
			panic(fmt.Sprintf("ixgo2: callback argument %d: expected %s, got %s", j+1, want, v.Type()))
		}
	case Structure:
		return DirectParam{Fields: p.Fields[j]}.makeRecord(v)
	default:
		v.check(k)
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
