package engine

import (
	"fmt"
	"reflect"
	"slices"
	"unsafe"

	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// HostEffect describes the strongest guarantee made by a binding. The
// default is conservative. Effects never authorize replaying a call.
type HostEffect uint8

const (
	EffectUnknown HostEffect = iota
	EffectReadOnly
	EffectPure
	EffectMutatesReceiver
	EffectCallbackOnce
)

type HostSpec struct {
	GoFunc            any
	Invoke            HostInvoker
	Effect            HostEffect
	Async             bool
	Direct            bool // Use a built-in scalar adapter when both invokers are nil.
	InvokeWithContext func(any, CallFrame)
	reenter           bool // The host invokes script methods without a callback parameter.
}

func (s *HostSpec) validAdapter() bool {
	if s.InvokeWithContext != nil {
		return s.Invoke == nil && !s.Direct && s.Effect == EffectUnknown
	}
	return s.Invoke != nil && s.Effect <= EffectCallbackOnce
}

func HostFunc[Sig any](invoke HostInvoker) HostSpec {
	var signature Sig
	return HostSpec{GoFunc: signature, Invoke: invoke}
}

type HostInvoker func(CallFrame)

type HostPredicate func(any, any) bool

// HostScalar is the register-safe scalar set used by generated getters and
// setters. Underlying-type terms keep named domain enums on the direct path.
type HostScalar interface {
	~int | ~int64 | ~bool | ~float64 | ~string
}

type HostGetter[R HostScalar] func(any) R
type HostQuery[A, R HostScalar] func(any, A) R
type HostAction func(any)
type HostSetter[A HostScalar] func(any, A)

type scalarBinding interface{ scalarAdapter() Host }

// Capture the concrete Go type at bind time. The script always calls the
// corresponding built-in scalar signature, including for named enums.
func (f HostGetter[R]) scalarAdapter() Host {
	result := scalarType[R]()
	h := Host{Native: hostScalarTypes(result.kind).getter, Call: scalarPrimitive(f)}
	h.method = func(r []Slot, d Reg, x *Slot, _ Reg) { r[d] = result.pack(f(hostAny(x))) }
	if h.Call == nil {
		h.Call = func(r []Slot, d, x, _ Reg) { r[d] = result.pack(f(hostAny(&r[x]))) }
	}
	return h
}

func (f HostQuery[A, R]) scalarAdapter() Host {
	arg, result := scalarType[A](), scalarType[R]()
	call := func(r []Slot, d Reg, x *Slot, y Reg) {
		r[d] = result.pack(f(hostAny(x), arg.read(&r[y])))
	}
	return Host{
		Native: methodSignature(reflect.TypeFor[func(any, A) R]()),
		method: call,
		Call:   func(r []Slot, d, x, y Reg) { call(r, d, &r[x], y) },
	}
}

func (f HostSetter[A]) scalarAdapter() Host {
	arg := scalarType[A]()
	h := Host{Native: hostScalarTypes(arg.kind).setter, Call: scalarPrimitive(f)}
	h.method = func(r []Slot, _ Reg, x *Slot, y Reg) { f(hostAny(x), arg.read(&r[y])) }
	if h.Call == nil {
		h.Call = func(r []Slot, _, x, y Reg) { f(hostAny(&r[x]), arg.read(&r[y])) }
	}
	return h
}

// Keep the primitive one-argument paths as direct as plain Go functions.
// Refer to these specializations only from typed scalar bindings so players
// without them need not link all getter and setter instantiations.
func scalarPrimitive(value any) adapter {
	switch f := value.(type) {
	case HostSetter[bool]:
		return func(r []Slot, _, x, y Reg) { f(hostAny(&r[x]), r[y].Bool()) }
	case HostSetter[int]:
		return func(r []Slot, _, x, y Reg) { f(hostAny(&r[x]), r[y].I) }
	case HostSetter[int64]:
		return func(r []Slot, _, x, y Reg) { f(hostAny(&r[x]), int64(r[y].I)) }
	case HostSetter[float64]:
		return func(r []Slot, _, x, y Reg) { f(hostAny(&r[x]), r[y].Float()) }
	case HostSetter[string]:
		return func(r []Slot, _, x, y Reg) { f(hostAny(&r[x]), r[y].Text()) }
	case HostGetter[bool]:
		return func(r []Slot, d, x, _ Reg) { r[d] = vm.Boolean(f(hostAny(&r[x]))) }
	case HostGetter[int]:
		return func(r []Slot, d, x, _ Reg) { r[d] = Slot{I: f(hostAny(&r[x]))} }
	case HostGetter[float64]:
		return func(r []Slot, d, x, _ Reg) { r[d] = vm.Number(f(hostAny(&r[x]))) }
	case HostGetter[string]:
		return func(r []Slot, d, x, _ Reg) { r[d] = vm.Str(f(hostAny(&r[x]))) }
	}
	return nil
}

// BindCommand adapts a receiver method through one shared resolver path.
func BindCommand[T any](resolve func(any) T, fn func(T)) any {
	if resolve == nil || fn == nil {
		return HostSpec{}
	}
	return HostAction(func(v any) { fn(resolve(v)) })
}

// BindGetter adapts a scalar receiver getter while retaining its named type.
func BindGetter[T any, R HostScalar](resolve func(any) T, fn func(T) R) any {
	if resolve == nil || fn == nil {
		return HostSpec{}
	}
	return HostGetter[R](func(v any) R { return fn(resolve(v)) })
}

// BindQuery adapts a scalar argument and result through two registers.
func BindQuery[T any, A, R HostScalar](resolve func(any) T, fn func(T, A) R) any {
	if resolve == nil || fn == nil {
		return HostSpec{}
	}
	return HostQuery[A, R](func(v any, a A) R { return fn(resolve(v), a) })
}

// BindCommandArg adapts a receiver method with one scalar argument.
func BindCommandArg[T any, A HostScalar](resolve func(any) T, fn func(T, A)) any {
	if resolve == nil || fn == nil {
		return HostSpec{}
	}
	return HostSetter[A](func(v any, a A) { fn(resolve(v), a) })
}

// BindCommandAny adapts a receiver method with one opaque argument.
func BindCommandAny[T any](resolve func(any) T, fn func(T, any)) any {
	if resolve == nil || fn == nil {
		return HostSpec{}
	}
	return HostFunc[func(any, any)](func(f CallFrame) {
		fn(resolve(f.Any(0)), f.Any(1))
	})
}

// BindCommandArgAny adapts a receiver method with a scalar and an opaque argument.
func BindCommandArgAny[T any, A HostScalar](resolve func(any) T, fn func(T, A, any)) any {
	if resolve == nil || fn == nil {
		return HostSpec{}
	}
	arg := scalarType[A]()
	return commandSpec[func(any, A, any)](func(f CallFrame) {
		fn(resolve(f.Any(0)), arg.read(f.arg(1)), f.Any(2))
	})
}

// BindCommandAnyArg adapts a receiver method with an opaque and a scalar argument.
func BindCommandAnyArg[T any, A HostScalar](resolve func(any) T, fn func(T, any, A)) any {
	if resolve == nil || fn == nil {
		return HostSpec{}
	}
	arg := scalarType[A]()
	return commandSpec[func(any, any, A)](func(f CallFrame) {
		fn(resolve(f.Any(0)), f.Any(1), arg.read(f.arg(2)))
	})
}

// BindCommand2Any adapts a receiver method with two opaque arguments.
func BindCommand2Any[T any](resolve func(any) T, fn func(T, any, any)) any {
	if resolve == nil || fn == nil {
		return HostSpec{}
	}
	return HostFunc[func(any, any, any)](func(f CallFrame) {
		fn(resolve(f.Any(0)), f.Any(1), f.Any(2))
	})
}

// BindCommand2 adapts a receiver method with two scalar arguments.
func BindCommand2[T any, A0, A1 HostScalar](resolve func(any) T, fn func(T, A0, A1)) any {
	if resolve == nil || fn == nil {
		return HostSpec{}
	}
	arg0, arg1 := scalarType[A0](), scalarType[A1]()
	return commandSpec[func(any, A0, A1)](func(f CallFrame) {
		fn(resolve(f.Any(0)), arg0.read(f.arg(1)), arg1.read(f.arg(2)))
	})
}

// BindCommand3 adapts a receiver method with three scalar arguments.
func BindCommand3[T any, A0, A1, A2 HostScalar](resolve func(any) T, fn func(T, A0, A1, A2)) any {
	if resolve == nil || fn == nil {
		return HostSpec{}
	}
	arg0, arg1, arg2 := scalarType[A0](), scalarType[A1](), scalarType[A2]()
	return commandSpec[func(any, A0, A1, A2)](func(f CallFrame) {
		fn(resolve(f.Any(0)), arg0.read(f.arg(1)), arg1.read(f.arg(2)), arg2.read(f.arg(3)))
	})
}

func commandSpec[Sig any](invoke HostInvoker) HostSpec {
	t := reflect.TypeFor[Sig]()
	if abi := methodSignature(t); abi != t {
		return HostSpec{GoFunc: reflect.Zero(abi).Interface(), Invoke: invoke}
	}
	return HostFunc[Sig](invoke)
}

// Receiver bindings use at most three arguments and a single result.
// Reuse the static signature unless a named scalar needs normalization.
func methodSignature(t reflect.Type) reflect.Type {
	var in [4]reflect.Type
	var out [1]reflect.Type
	changed := false
	normalize := func(v reflect.Type) reflect.Type {
		if u := hostScalarTypes(v.Kind()).value; u != nil && u != v {
			changed = true
			return u
		}
		return v
	}
	for i := 1; i < t.NumIn(); i++ {
		in[i] = normalize(t.In(i))
	}
	if t.NumOut() != 0 {
		out[0] = normalize(t.Out(0))
	}
	if !changed {
		return t
	}
	in[0] = t.In(0)
	return reflect.FuncOf(in[:t.NumIn()], out[:t.NumOut()], false)
}

// A named scalar and its underlying type have identical size, alignment
// and GC pointer layout. Only scalarType constructs a codec. The tag is
// derived from T, never supplied by a caller or read from bytecode.
type scalarCodec[T HostScalar] struct{ kind reflect.Kind }

func scalarType[T HostScalar]() scalarCodec[T] {
	return scalarCodec[T]{reflect.TypeFor[T]().Kind()}
}

func (c scalarCodec[T]) read(s *Slot) (v T) {
	p := unsafe.Pointer(&v)
	switch c.kind {
	case reflect.Int:
		*(*int)(p) = s.I
	case reflect.Int64:
		*(*int64)(p) = int64(s.I)
	case reflect.Bool:
		*(*bool)(p) = s.Bool()
	case reflect.Float64:
		*(*float64)(p) = s.Float()
	case reflect.String:
		*(*string)(p) = s.Text()
	default:
		panic("ixgo2: unsupported host scalar")
	}
	return
}

func (c scalarCodec[T]) pack(v T) Slot {
	p := unsafe.Pointer(&v)
	switch c.kind {
	case reflect.Int:
		return Slot{I: *(*int)(p)}
	case reflect.Int64:
		return Slot{I: int(*(*int64)(p))}
	case reflect.Bool:
		return vm.Boolean(*(*bool)(p))
	case reflect.Float64:
		return vm.Number(*(*float64)(p))
	case reflect.String:
		return vm.Str(*(*string)(p))
	default:
		panic("ixgo2: unsupported host scalar")
	}
}

type scalarABI struct{ value, getter, setter reflect.Type }

func scalarTypes[T HostScalar]() scalarABI {
	return scalarABI{reflect.TypeFor[T](), reflect.TypeFor[func(any) T](), reflect.TypeFor[func(any, T)]()}
}

func hostScalarTypes(k reflect.Kind) scalarABI {
	switch k {
	case reflect.Int:
		return scalarTypes[int]()
	case reflect.Int64:
		return scalarTypes[int64]()
	case reflect.Bool:
		return scalarTypes[bool]()
	case reflect.Float64:
		return scalarTypes[float64]()
	case reflect.String:
		return scalarTypes[string]()
	default:
		return scalarABI{}
	}
}

type hostLayout = hostabi.Layout[Kind]

type hostBinding struct {
	mirror     reflect.Type
	update     fieldUpdate
	Pair       func(dst, x, y *Slot)
	Triple     func(dst, x, y, z *Slot)
	voidFn     func()
	local      adapter
	invoke     HostInvoker
	Site       HostCallSite
	borrowPair bool // borrows scalar pointers synchronously, returns a scalar
	reflected  bool
	layout     *hostLayout
}

// Static adapters and reflected Go functions share one layout. A script
// frame provides instance access and supports reentry and suspension.
func bindABI(name string, v reflect.Value, spec *HostSpec) (Host, error) {
	mode := hostabi.Reflected
	if spec != nil {
		if v.Kind() != reflect.Func || !spec.validAdapter() {
			return Host{}, fmt.Errorf("%s: invalid host spec", name)
		}
		mode = hostabi.Static
		if spec.Effect == EffectReadOnly {
			mode = hostabi.StaticReadOnly
		}
	}
	p, err := hostabi.LayoutFor(v.Type(), mode, hostSlot)
	if err != nil {
		return Host{}, fmt.Errorf("%s: %w", name, err)
	}
	h := Host{Native: p.Type, ABI: true, Origin: HostOrigin{Name: name, External: true}}
	// Choose the direct map adapter only after checking the shared layout.
	if spec == nil && len(p.In) == 1 && p.In[0].ScalarMap() {
		if h.Call = p.In[0].mapLayout().Bind(v.Interface()); h.Call != nil {
			return h, nil
		}
	}
	async := spec != nil && spec.Async
	reenter := spec != nil && spec.reenter
	contextual := spec != nil && spec.InvokeWithContext != nil
	once := spec != nil && spec.Effect == EffectCallbackOnce
	if once && (len(p.Callbacks) != 1 || async) {
		return Host{}, fmt.Errorf("%s: EffectCallbackOnce requires one synchronous callback parameter", name)
	}
	if len(p.Callbacks) != 0 || async || contextual || reenter {
		// Reentry may precede write-back of borrowed arguments.
		if slices.ContainsFunc(p.In, func(k Kind) bool { return k.ScriptOnly() && k != PointerKind && k != Structure }) {
			return Host{}, fmt.Errorf("%s: borrowed host arguments cannot be combined with callbacks", name)
		}
		if spec != nil && spec.Effect != EffectUnknown && !once {
			return Host{}, fmt.Errorf("%s: callbacks require EffectUnknown or a synchronous EffectCallbackOnce adapter", name)
		}
		h.Origin.Signature = NativeSignature(p.Type, hostabi.ImageCall)
		h.Callback = &CallbackHost{
			Origin: h.Origin, layout: p, async: async, reenter: reenter,
			site: hostSite(p, EffectUnknown).at(Reg(len(p.In))+1, 0, 1),
		}
		if once {
			for j := range p.Callbacks {
				h.Callback.once = Reg(j + 1)
			}
		}
		if spec == nil {
			if run := callbackAdapter(v.Interface()); run != nil {
				h.Callback.run = run
				return h, nil
			}
		}
	}
	if spec == nil {
		spec = &HostSpec{Invoke: reflectInvoker(v, p)}
		if spec.Invoke == nil {
			return Host{}, fmt.Errorf("%s: unsupported host function %v with ixgo2_noreflect", name, v.Type())
		}
	}
	if h.Callback != nil {
		if mode != hostabi.Reflected {
			h.Callback.direct = spec.Invoke
			h.Callback.withContext = spec.InvokeWithContext
		}
		h.Callback.run = h.Callback.staticCallback(spec.Invoke)
		return h, nil
	}
	b := &hostBinding{
		invoke: spec.Invoke, Site: hostSite(p, spec.Effect), layout: p,
		reflected: mode == hostabi.Reflected,
	}
	h.Binding = b
	h.Call = func(r []Slot, d, x, y Reg) {
		b.invoke(CallFrame{regs: r, site: b.Site.at(d, x, y), layout: b.layout})
	}
	return h, nil
}

// Tracing, nested callbacks and cold scalar guards can bypass the direct
// instruction. Supply the same instance whenever the binding uses a frame.
func (fn *Function) invokeHost(i *Instance, regs []Slot, d, index Reg) {
	h := &fn.Calls[index]
	if int(index) < len(fn.CallPlans) {
		p := &fn.CallPlans[index]
		if b := p.binding; b != nil && b.invoke != nil && !p.Table && p.Boxed == nil {
			b.invoke(CallFrame{regs: regs, site: b.Site.at(d, h.X, h.Y), layout: b.layout, instance: i})
			return
		}
	}
	h.Invoke(regs, d, h.X, h.Y)
}

// Closures may share code, so identify bindings by name.
type HostOrigin struct {
	Name, Signature           string
	External, Linked, Private bool
}

// HostCall is the complete .ixb call record, independent of a live binding.
type HostCall struct {
	Table  bool
	Origin HostOrigin
	Boxed  *BoxedCallPlan
	X, Y   Reg
	Method bool // receiver comes from an explicitly declared native handle
}

// HostCallPlan adds the widths and adapter resolved at link time.
type HostCallPlan struct {
	HostCall
	In, Out int
	output  bool
	binding *hostBinding
}

// Printed output and instance-specific functions need the current
// instance, even when the default adapter has a direct native signature.
func (p *HostCallPlan) usesInstance() bool {
	return p.output || p.binding != nil && p.binding.local != nil
}

func (p HostCallPlan) local() bool { return !p.Table && p.Origin.Name == "" }

// Keep the registered signature in the image. Library adapters supply their
// own native signature and the builtin printers have no Go declaration.
func (h Host) CallSignature() string {
	if h.Origin.Private || h.Native == nil {
		return h.Origin.Signature
	}
	return NativeSignature(h.Native, hostabi.ImageCall)
}

func (p *HostCallPlan) Bind(h Host) NativeCall {
	p.binding = h.Binding
	call := NativeCall{X: p.X, Y: p.Y, Invoke: h.Call, Scalar: h.Scalar}
	if p.Method {
		call.Method = h.method
	}
	if sig := h.Native; sig != nil {
		p.In, p.Out = sig.NumIn(), sig.NumOut()
		if b := h.Binding; b != nil && b.layout != nil {
			call.CheckResults = slices.Contains(b.layout.Out, AnyKind)
		} else {
			call.CheckResults = p.Out != 0 && sig.Out(0) == reflect.TypeFor[any]()
		}
	}
	if p.Boxed != nil {
		// Only the built-in printers lack a signature. Replacements of
		// fmt functions carry the same signature but are not FormatBindings.
		p.output = h.Native == nil || h.Formatted && (p.Origin.Name == "fmt.Print" || p.Origin.Name == "fmt.Println" || p.Origin.Name == "fmt.Printf")
		return p.Boxed.bind(h.Boxed)
	}
	return call
}

// Table functions and dynamically bound callbacks own their result layout.
// Built-in register adapters return any only as the first result.
func (fn *Function) restoreHostResults(i *Instance, dst []Slot, call Reg) {
	if fn.nativeCallback || fn.CallPlans[call].Table {
		i.restoreOwners(dst, fn.Results)
	} else if b := fn.CallPlans[call].binding; b != nil && b.layout != nil {
		i.restoreOwners(dst, b.layout.Out)
	} else {
		i.restoreOwner(&dst[0])
	}
}

func (f *Function) RecordAddress(r Reg, origin HostOrigin) {
	if f.addresses == nil {
		f.addresses = make(map[Reg]HostOrigin)
	}
	f.addresses[r] = origin
}

// Resolve once, then call a concrete Go function with registers as operands.
// HasDirectAdapter probes the same switch during binding generation.
func Adapt(value any) (h Host) {
	switch f := value.(type) {
	case func() reflect.Type:
		h.Call = func(r []Slot, d, x, y Reg) { r[d] = Slot{X: f()} }
	case func(any) reflect.Type:
		// Reflect interpreted values through the script view. Other host
		// functions with this signature must still run their own code.
		if reflect.ValueOf(f).Pointer() == reflect.ValueOf(reflect.TypeOf).Pointer() {
			return Adapt(viewOf)
		}
		h.Call = func(r []Slot, d, x, y Reg) { r[d] = Slot{X: f(Value{r[x], AnyKind}.Interface())} }
	case func(any) Type:
		h.Call = func(r []Slot, d, x, _ Reg) { r[d] = Slot{X: f(r[x].X)} }
	case func(Type) Type:
		h.Call = func(r []Slot, d, x, _ Reg) {
			t, _ := r[x].X.(Type)
			r[d] = Slot{X: f(t)}
		}
	case func(any, int) any:
		return binaryHost(func(dst, x, y *Slot) {
			if directArguments(x, nil) {
				*dst = Slot{X: f(x.X, y.I)}
				return
			}
			withArguments(x, nil, func(a, _ any) { *dst = Slot{X: f(a, y.I)} })
		})
	case func(any, int) int:
		return borrowedPair(func(dst, x, y *Slot) {
			if directArguments(x, nil) {
				dst.PutInt(f(x.X, y.I))
				return
			}
			withArguments(x, nil, func(a, _ any) { *dst = vm.Integer(f(a, y.I)) })
		})
	case func(any, int) float64:
		return borrowedPair(func(dst, x, y *Slot) {
			if directArguments(x, nil) {
				dst.PutFloat(f(x.X, y.I))
				return
			}
			withArguments(x, nil, func(a, _ any) { *dst = vm.Number(f(a, y.I)) })
		})
	case HostAction:
		h.Call = func(r []Slot, _, x, _ Reg) { f(hostAny(&r[x])) }
		h.method = func(_ []Slot, _ Reg, x *Slot, _ Reg) { f(hostAny(x)) }
	case scalarBinding:
		return f.scalarAdapter()
	case HostPredicate:
		return binaryHost(func(dst, x, y *Slot) {
			*dst = vm.Boolean(f(hostAny(x), hostAny(y)))
		})
	case func(any, any) bool:
		return borrowedPair(func(dst, x, y *Slot) {
			if directArguments(x, y) {
				dst.PutBool(f(x.X, y.X))
				return
			}
			withArguments(x, y, func(a, b any) { *dst = vm.Boolean(f(a, b)) })
		})
	case func(any, any) int:
		return borrowedPair(func(dst, x, y *Slot) {
			if directArguments(x, y) {
				dst.PutInt(f(x.X, y.X))
				return
			}
			withArguments(x, y, func(a, b any) { *dst = vm.Integer(f(a, b)) })
		})
	case func(any, any) any:
		return binaryHost(func(dst, x, y *Slot) {
			if directArguments(x, y) {
				*dst = Slot{X: f(x.X, y.X)}
				return
			}
			withArguments(x, y, func(a, b any) { *dst = Slot{X: f(a, b)} })
		})
	case func(any, any) float64:
		return borrowedPair(func(dst, x, y *Slot) {
			if directArguments(x, y) {
				dst.PutFloat(f(x.X, y.X))
				return
			}
			withArguments(x, y, func(a, b any) { *dst = vm.Number(f(a, b)) })
		})
	case func(any, int, any):
		return ternaryHost(func(_, x, y, z *Slot) {
			if directArguments(x, z) {
				f(x.X, y.I, z.X)
				return
			}
			withArguments(x, z, func(a, c any) { f(a, y.I, c) })
		})
	case func(any, int, int):
		return ternaryHost(func(_, x, y, z *Slot) {
			if directArguments(x, nil) {
				f(x.X, y.I, z.I)
				return
			}
			withArguments(x, nil, func(a, _ any) { f(a, y.I, z.I) })
		})
	case func(any, int, int) bool:
		return ternaryHost(func(dst, x, y, z *Slot) {
			if directArguments(x, nil) {
				dst.PutBool(f(x.X, y.I, z.I))
				return
			}
			withArguments(x, nil, func(a, _ any) { *dst = vm.Boolean(f(a, y.I, z.I)) })
		})
	case func(any, int, float64) bool:
		return ternaryHost(func(dst, x, y, z *Slot) {
			if directArguments(x, nil) {
				dst.PutBool(f(x.X, y.I, z.Float()))
				return
			}
			withArguments(x, nil, func(a, _ any) { *dst = vm.Boolean(f(a, y.I, z.Float())) })
		})
	case func(any, any, int) bool:
		return ternaryHost(func(dst, x, y, z *Slot) {
			if directArguments(x, y) {
				dst.PutBool(f(x.X, y.X, z.I))
				return
			}
			withArguments(x, y, func(a, b any) { *dst = vm.Boolean(f(a, b, z.I)) })
		})
	case func(any, int, any) bool:
		return ternaryHost(func(dst, x, y, z *Slot) {
			if directArguments(x, z) {
				dst.PutBool(f(x.X, y.I, z.X))
				return
			}
			withArguments(x, z, func(a, c any) { *dst = vm.Boolean(f(a, y.I, c)) })
		})
	case func(any) any:
		h.Call = func(r []Slot, d, x, _ Reg) {
			if directArguments(&r[x], nil) {
				r[d] = Slot{X: f(r[x].X)}
				return
			}
			withArguments(&r[x], nil, func(a, _ any) { r[d] = Slot{X: f(a)} })
		}
	case func(any) (any, error):
		h.Call = func(r []Slot, d, x, _ Reg) {
			if directArguments(&r[x], nil) {
				r[d], r[d+1] = anyResult(f(r[x].X))
				return
			}
			withArguments(&r[x], nil, func(a, _ any) { r[d], r[d+1] = anyResult(f(a)) })
		}
	case func(any, any) (any, error):
		h.Call = func(r []Slot, d, x, y Reg) {
			if directArguments(&r[x], &r[y]) {
				r[d], r[d+1] = anyResult(f(r[x].X, r[y].X))
				return
			}
			withArguments(&r[x], &r[y], func(a, b any) { r[d], r[d+1] = anyResult(f(a, b)) })
		}
	case func(...any) error:
		h.Boxed = func(d []Slot, _, tail []any) { d[0] = Slot{X: f(tail...)} }
	case func(...any) string:
		h.Boxed = func(d []Slot, _, tail []any) { d[0] = vm.Str(f(tail...)) }
	case func(string, ...any) error:
		h.Boxed = func(d []Slot, args, tail []any) { d[0] = Slot{X: f(args[0].(string), tail...)} }
	case func(string, ...any) string:
		h.Boxed = func(d []Slot, args, tail []any) { d[0] = vm.Str(f(args[0].(string), tail...)) }
	case func(...any) (int, error):
		h.Boxed = func(d []Slot, _, tail []any) { d[0], d[1] = vm.IntResult(f(tail...)) }
	case func(string, ...any) (int, error):
		h.Boxed = func(d []Slot, args, tail []any) { d[0], d[1] = vm.IntResult(f(args[0].(string), tail...)) }
	case func() func():
		h.Call = func(r []Slot, d, _, _ Reg) {
			fn := f()
			if fn == nil {
				r[d] = Slot{}
				return
			}
			r[d] = Slot{X: adapter(func([]Slot, Reg, Reg, Reg) { fn() })}
		}
	case func():
		h.Binding = &hostBinding{voidFn: f}
		h.Call = func(r []Slot, d, x, y Reg) { f() }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, y Reg) { f() })
	default:
		h.Call, h.Scalar = vm.Adapt(value)
	}
	return h
}

func borrowedPair(pair func(dst, x, y *Slot)) Host {
	h := binaryHost(pair)
	h.Binding.borrowPair = true
	return h
}

// Common dynamic operators take two register addresses. The same binding
// works for direct calls and for adapters reading non-adjacent fields.
func binaryHost(pair func(dst, x, y *Slot)) Host {
	return Host{
		Binding: &hostBinding{Pair: pair},
		Call:    func(r []Slot, d, x, y Reg) { pair(&r[d], &r[x], &r[y]) },
	}
}

func ternaryHost(triple func(dst, x, y, z *Slot)) Host {
	return Host{
		Binding: &hostBinding{Triple: triple},
		Call:    func(r []Slot, d, x, _ Reg) { triple(&r[d], &r[x], &r[x+1], &r[x+2]) },
	}
}

func anyResult(v any, err error) (Slot, Slot) {
	return Slot{X: v}, Slot{X: err}
}

// Check only the interface operands. A nil second slot means a single any.
// Keep this test inline so primitive calls need neither borrowing nor a wrapper.
func directArguments(x, y *Slot) bool {
	return directHostAny(x.X) && (y == nil || directHostAny(y.X))
}

func directHostAny(x any) bool {
	_, bound := x.(*NativeBinding)
	return !bound && !needsBorrow(x)
}

// Unbox named values before deciding which arguments need a borrow.
// A pointer and a field of the same record must share one borrow scope.
func withArguments(x, y *Slot, call func(any, any)) {
	args := [2]any{hostAny(x)}
	if y != nil {
		args[1] = hostAny(y)
	}
	if err := withNative(args[:], func() error {
		call(args[0], args[1])
		return nil
	}); err != nil {
		panic(err)
	}
}
