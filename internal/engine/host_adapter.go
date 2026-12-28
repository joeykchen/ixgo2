package engine

import (
	"fmt"
	"reflect"
	"slices"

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

func (f HostGetter[R]) hostScalarSlot(v any) Slot {
	return makeScalarRegister(f(v))
}

type HostAction func(any)
type HostSetter[A HostScalar] func(any, A)

func (f HostSetter[A]) hostScalarSet(v any, slot *Slot) { f(v, scalarValue[A](slot)) }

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
	return commandSpec[func(any, A, any)](func(f CallFrame) {
		fn(resolve(f.Any(0)), scalarValue[A](f.arg(1)), f.Any(2))
	})
}

// BindCommandAnyArg adapts a receiver method with an opaque and a scalar argument.
func BindCommandAnyArg[T any, A HostScalar](resolve func(any) T, fn func(T, any, A)) any {
	if resolve == nil || fn == nil {
		return HostSpec{}
	}
	return commandSpec[func(any, any, A)](func(f CallFrame) {
		fn(resolve(f.Any(0)), f.Any(1), scalarValue[A](f.arg(2)))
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
	return commandSpec[func(any, A0, A1)](func(f CallFrame) {
		fn(resolve(f.Any(0)), scalarValue[A0](f.arg(1)), scalarValue[A1](f.arg(2)))
	})
}

// BindCommand3 adapts a receiver method with three scalar arguments.
func BindCommand3[T any, A0, A1, A2 HostScalar](resolve func(any) T, fn func(T, A0, A1, A2)) any {
	if resolve == nil || fn == nil {
		return HostSpec{}
	}
	return commandSpec[func(any, A0, A1, A2)](func(f CallFrame) {
		fn(resolve(f.Any(0)), scalarValue[A0](f.arg(1)), scalarValue[A1](f.arg(2)), scalarValue[A2](f.arg(3)))
	})
}

// Commands expose the script ABI even when a method takes named scalars.
// Reuse the static signature when no parameter needs normalization.
func commandSpec[Sig any](invoke HostInvoker) HostSpec {
	spec := HostFunc[Sig](invoke)
	t := reflect.TypeFor[Sig]()
	var in [4]reflect.Type
	changed := false
	for i := range t.NumIn() {
		in[i] = hostScalarABITypeFor(t.In(i))
		changed = changed || in[i] != t.In(i)
	}
	if changed {
		spec.GoFunc = reflect.Zero(reflect.FuncOf(in[:t.NumIn()], nil, false)).Interface()
	}
	return spec
}

func scalarValue[T HostScalar](slot *Slot) T {
	var value T
	dst := reflect.ValueOf(&value).Elem()
	switch dst.Kind() {
	case reflect.Int, reflect.Int64:
		dst.SetInt(int64(slot.I))
	case reflect.Bool:
		dst.SetBool(slot.Bool())
	case reflect.Float64:
		dst.SetFloat(slot.Float())
	case reflect.String:
		dst.SetString(slot.Text())
	}
	return value
}

func makeScalarRegister(value any) Slot {
	rv := reflect.ValueOf(value)
	switch rv.Kind() {
	case reflect.Int, reflect.Int64:
		return Slot{I: int(rv.Int())}
	case reflect.Bool:
		return vm.Boolean(rv.Bool())
	case reflect.Float64:
		return vm.Number(rv.Float())
	case reflect.String:
		return vm.Str(rv.String())
	default:
		panic("ixgo2: unsupported host scalar")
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
	contextual := spec != nil && spec.InvokeWithContext != nil
	once := spec != nil && spec.Effect == EffectCallbackOnce
	if once && (len(p.Callbacks) != 1 || async) {
		return Host{}, fmt.Errorf("%s: EffectCallbackOnce requires one synchronous callback parameter", name)
	}
	if len(p.Callbacks) != 0 || async || contextual {
		// Reentry may precede write-back of borrowed arguments.
		if slices.ContainsFunc(p.In, func(k Kind) bool { return k.ScriptOnly() && k != PointerKind && k != Structure }) {
			return Host{}, fmt.Errorf("%s: borrowed host arguments cannot be combined with callbacks", name)
		}
		if spec != nil && spec.Effect != EffectUnknown && !once {
			return Host{}, fmt.Errorf("%s: callbacks require EffectUnknown or a synchronous EffectCallbackOnce adapter", name)
		}
		h.Origin.Signature = NativeSignature(p.Type, hostabi.ImageCall)
		h.Callback = &CallbackHost{
			Origin: h.Origin, layout: p, async: async,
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
	case HostSetter[bool]:
		h.Call = func(r []Slot, _, x, y Reg) { f(hostAny(&r[x]), r[y].Bool()) }
	case HostSetter[int]:
		h.Call = func(r []Slot, _, x, y Reg) { f(hostAny(&r[x]), r[y].I) }
	case HostSetter[int64]:
		h.Call = func(r []Slot, _, x, y Reg) { f(hostAny(&r[x]), int64(r[y].I)) }
	case HostSetter[float64]:
		h.Call = func(r []Slot, _, x, y Reg) { f(hostAny(&r[x]), r[y].Float()) }
	case HostSetter[string]:
		h.Call = func(r []Slot, _, x, y Reg) { f(hostAny(&r[x]), r[y].Text()) }
	case interface{ hostScalarSet(any, *Slot) }:
		h.Call = func(r []Slot, _, x, y Reg) { f.hostScalarSet(hostAny(&r[x]), &r[y]) }
	case HostGetter[bool]:
		h.Call = func(r []Slot, d, x, _ Reg) { r[d] = vm.Boolean(f(hostAny(&r[x]))) }
	case HostGetter[int]:
		h.Call = func(r []Slot, d, x, _ Reg) { r[d] = Slot{I: f(hostAny(&r[x]))} }
	case HostGetter[float64]:
		h.Call = func(r []Slot, d, x, _ Reg) { r[d] = vm.Number(f(hostAny(&r[x]))) }
	case HostGetter[string]:
		h.Call = func(r []Slot, d, x, _ Reg) { r[d] = vm.Str(f(hostAny(&r[x]))) }
	case interface{ hostScalarSlot(any) Slot }:
		h.Call = func(r []Slot, d, x, _ Reg) { r[d] = f.hostScalarSlot(hostAny(&r[x])) }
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
