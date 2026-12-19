package engine

import (
	"fmt"
	"reflect"
	"slices"

	hostabi "github.com/goplus/ixgo2/internal/host"
	"github.com/goplus/ixgo2/internal/vm"
)

// HostEffect describes the strongest guarantee made by a binding. The
// default is conservative. Effects never authorize replaying a call.
type HostEffect uint8

const (
	EffectUnknown HostEffect = iota
	EffectReadOnly
	EffectPure
	EffectMutatesReceiver
)

type HostSpec struct {
	GoFunc any
	Invoke HostInvoker
	Effect HostEffect
}

func HostFunc[Sig any](invoke HostInvoker) HostSpec {
	var signature Sig
	return HostSpec{GoFunc: signature, Invoke: invoke}
}

type HostInvoker func(CallFrame)

// HostCallSite describes one call. Two arguments can occupy nonadjacent
// registers. Larger argument lists and all result lists are contiguous.
type HostCallSite struct {
	ArgBase, ArgCount, Second uint16
	ResBase, ResCount         uint16
	Variadic                  bool
	Effect                    HostEffect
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

func (f CallFrame) arg(i int) *Slot {
	if uint(i) >= uint(f.site.ArgCount) {
		panic("ixgo2: host argument out of range")
	}
	if i == 1 && f.site.ArgCount == 2 {
		return &f.regs[f.site.Second]
	}
	return &f.regs[int(f.site.ArgBase)+i]
}

func (f CallFrame) res(i int) *Slot {
	if uint(i) >= uint(f.site.ResCount) {
		panic("ixgo2: host result out of range")
	}
	if f.callback != nil {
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

func putIntSlot(dst *Slot, v int) {
	if dst.Kind != vm.IntKind || dst.X != nil {
		*dst = vm.Integer(v)
	} else {
		dst.I = v
	}
}

func putFloatSlot(dst *Slot, v float64) {
	if dst.Kind != vm.FloatKind || dst.X != nil {
		*dst = vm.Number(v)
	} else {
		dst.F = v
	}
}

func putBoolSlot(dst *Slot, v bool) {
	if dst.Kind != vm.BoolKind || dst.X != nil {
		*dst = vm.Boolean(v)
	} else {
		dst.B = v
	}
}

func putAnySlot(dst *Slot, v any) {
	if dst.Kind == 0 && dst.Text == "" {
		dst.X = v
	} else {
		*dst = Slot{X: v}
	}
}

func directHostAny(arg *Slot) (any, bool) {
	switch arg.X.(type) {
	case *NativeBinding, *scriptBox, []any:
		return nil, false
	}
	return arg.X, true
}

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
func (f CallFrame) SetInt(i int, v int) {
	d := f.res(i)
	if d.X == nil && d.Text == "" {
		d.I, d.F, d.B, d.Kind = v, 0, false, 0
		return
	}
	*d = Slot{I: v}
}
func (f CallFrame) SetFloat64(i int, v float64) {
	d := f.res(i)
	if d.X == nil && d.Text == "" {
		d.I, d.F, d.B, d.Kind = 0, v, false, 0
		return
	}
	*d = Slot{F: v}
}
func (f CallFrame) SetComplex128(i int, v complex128) { f.put(i, ComplexSlot(v)) }
func (f CallFrame) SetBool(i int, v bool) {
	d := f.res(i)
	if d.X == nil && d.Text == "" {
		d.I, d.F, d.B, d.Kind = 0, 0, v, 0
		return
	}
	*d = Slot{B: v}
}
func (f CallFrame) SetString(i int, v string) { f.put(i, Slot{Text: v}) }
func (f CallFrame) SetAny(i int, v any) {
	d := f.res(i)
	if d.Text == "" {
		d.I, d.F, d.B, d.Kind, d.X = 0, 0, false, 0, v
		return
	}
	*d = Slot{X: v}
}
func (f CallFrame) SetError(i int, v error) { f.put(i, Slot{X: v}) }

func HostSlice[T any](f CallFrame, i int) []T {
	if x := f.arg(i).X; x != nil {
		return x.([]T)
	}
	return nil
}
func SetHostSlice[T any](f CallFrame, i int, v []T) { f.put(i, Slot{X: v}) }
func HostMap[K MapScalar, V any](f CallFrame, i int) map[K]V {
	return sharedEntries[K, V](f.arg(i).X)
}
func SetHostMap[K MapScalar, V any](f CallFrame, i int, v map[K]V) {
	var result Slot
	if v != nil {
		result = Slot{I: int(f.layout.Out[i]), X: sharedMap[K, V](v)}
	}
	f.put(i, result)
}

// SliceValue wraps an ordinary scalar slice or []any without copying it.
func SliceValue[T any](v []T) Value {
	t := reflect.TypeFor[T]()
	if t == reflect.TypeFor[any]() {
		return Value{Slot{X: v}, AnySlice}
	}
	if k := t.Kind(); hostabi.Scalar(t) && int(k) < len(storedArrays) {
		if ops := storedArrays[k]; ops != nil && ops.elem == t {
			return Value{Slot{X: v}, ops.Slice}
		}
	}
	panic("ixgo2: unsupported host slice element " + t.String())
}

// ArrayValue copies the elements of a scalar array argument into a script
// array of the same length. Pass a[:] for an array a.
func ArrayValue[T any](elements []T) Value {
	elem := reflect.TypeFor[T]()
	length := int64(len(elements))
	if !hostabi.Scalar(elem) || length > ArrayLimit(elem.Kind() == reflect.Uint8) {
		panic("ixgo2: invalid host array type or length")
	}
	k := SliceValue(elements).k.Sequence().Elem
	return Value{Slot{X: slices.Clone(elements)}, ArrayOf(k, length)}
}

type hostLayout = hostabi.Layout[Kind]

type hostBinding struct {
	Pair   func(dst, x, y *Slot)
	Triple func(dst, x, y, z *Slot)
	voidFn func()
	invoke HostInvoker
	Site   HostCallSite
	layout *hostLayout
}

func (s HostCallSite) at(d, x, y Reg) HostCallSite {
	s.ArgBase, s.Second, s.ResBase = x, y, d
	return s
}

// Static adapters and reflected Go functions share one layout. Only
// functions that accept script callbacks need a parked host frame.
func bindABI(name string, v reflect.Value, spec *HostSpec) (Host, error) {
	if spec != nil && (v.Kind() != reflect.Func || spec.Invoke == nil || spec.Effect > EffectMutatesReceiver) {
		return Host{}, fmt.Errorf("%s: invalid host spec", name)
	}
	mode := hostabi.Reflected
	if spec != nil {
		mode = hostabi.Static
	}
	p, err := hostabi.LayoutFor(v.Type(), mode, hostSlot)
	if err != nil {
		return Host{}, fmt.Errorf("%s: %w", name, err)
	}
	h := Host{Native: p.Type, ABI: true, Origin: HostOrigin{Name: name, External: true}}
	// Choose the direct map adapter only after checking the shared layout.
	if spec == nil && len(p.In) == 1 && p.In[0].IsMap() && p.In[0].ScalarMap() {
		if h.Call = p.In[0].mapLayout().bind(v.Interface()); h.Call != nil {
			return h, nil
		}
	}
	if len(p.Callbacks) != 0 {
		// Reentry may precede write-back of borrowed arguments.
		if slices.ContainsFunc(p.In, func(k Kind) bool { return k.ScriptOnly() && k != PointerKind && k != Structure }) {
			return Host{}, fmt.Errorf("%s: borrowed host arguments cannot be combined with callbacks", name)
		}
		if spec != nil && spec.Effect != EffectUnknown {
			return Host{}, fmt.Errorf("%s: callbacks require EffectUnknown", name)
		}
		h.Origin.Signature = v.Type().String()
		h.Callback = &CallbackHost{Origin: h.Origin, layout: p}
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
		h.Callback.run = staticCallback(p, spec.Invoke)
		return h, nil
	}
	b := &hostBinding{invoke: spec.Invoke, Site: hostSite(p, spec.Effect), layout: p}
	h.Binding = b
	h.Call = func(r []Slot, d, x, y Reg) {
		b.invoke(CallFrame{regs: r, site: b.Site.at(d, x, y), layout: b.layout})
	}
	return h, nil
}

// The parked host exchanges results with the interpreter through its
// session. An intervening callback can move the underlying register stack.
type hostReentry struct {
	invoke  callbackInvoker
	results []Slot
}

func hostSite(p *hostLayout, effect HostEffect) HostCallSite {
	return HostCallSite{ArgCount: Reg(len(p.In)), ResCount: Reg(len(p.Out)), Variadic: p.Type.IsVariadic(), Effect: effect}
}

func staticCallback(p *hostLayout, fn HostInvoker) callbackFunc {
	site := hostSite(p, EffectUnknown)
	site.Second = 1
	return func(args []Slot, invoke callbackInvoker, results []Slot) {
		fn(CallFrame{args, site, p, &hostReentry{invoke, results}})
	}
}

type HostCallback func(...Value) []Value

// Callback returns nil for a typed nil function. Capture only the closure,
// never the caller's borrowed frame.
func (f CallFrame) Callback(i int) HostCallback {
	p := f.layout.Callbacks[i]
	if p == nil {
		panic("ixgo2: expected a callback parameter")
	}
	cl, _ := f.arg(i).X.(*Closure)
	if cl == nil {
		return nil
	}
	invoke := f.callback.invoke
	return func(args ...Value) []Value {
		if len(args) != len(p.In) {
			panic("ixgo2: callback argument count mismatch")
		}
		regs := make([]Slot, len(args))
		for j, k := range p.In {
			args[j].check(k)
			regs[j] = args[j].plainSlot()
		}
		values := invoke(cl, regs)
		out := make([]Value, len(p.Out))
		for j, k := range p.Out {
			out[j] = Value{values[j], k}
		}
		return out
	}
}

// Script calls and direct adapters share one typed variadic slice. Passing
// the slice through preserves nil and aliases on spread calls.
func variadicAdapter[T any](fn func(...T) T, put func(T) Slot) adapter {
	return func(r []Slot, d, x, _ Reg) {
		r[d] = put(fn(sliceOf[T](r[x].X)...))
	}
}

// Resolve once, then call a concrete Go function with registers as operands.
// HasDirectAdapter probes the same switch during binding generation.
func Adapt(value any) (h Host) {
	switch f := value.(type) {
	case func() reflect.Type:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].X = f() }
	case func(any) reflect.Type:
		// Reflect interpreted values through the script view. Other host
		// functions with this signature must still run their own code.
		if reflect.ValueOf(f).Pointer() == reflect.ValueOf(reflect.TypeOf).Pointer() {
			return Adapt(viewOf)
		}
		h.Call = func(r []Slot, d, x, y Reg) { r[d].X = f(Value{r[x], AnyKind}.Interface()) }
	case func(any) Type:
		h.Call = func(r []Slot, d, x, _ Reg) { r[d].X = f(r[x].X) }
	case func(Type) Type:
		h.Call = func(r []Slot, d, x, _ Reg) {
			t, _ := r[x].X.(Type)
			r[d].X = f(t)
		}
	case func(any, int) any:
		return binaryHost(func(dst, x, y *Slot) {
			if a, ok := directHostAny(x); ok {
				putAnySlot(dst, f(a, y.I))
				return
			}
			withArguments(hostAny(x), nil, func(a, _ any) { *dst = Slot{X: f(a, y.I)} })
		})
	case func(any, int) int:
		return binaryHost(func(dst, x, y *Slot) {
			if a, ok := directHostAny(x); ok {
				putIntSlot(dst, f(a, y.I))
				return
			}
			withArguments(hostAny(x), nil, func(a, _ any) { *dst = vm.Integer(f(a, y.I)) })
		})
	case func(any, int) float64:
		return binaryHost(func(dst, x, y *Slot) {
			if a, ok := directHostAny(x); ok {
				putFloatSlot(dst, f(a, y.I))
				return
			}
			withArguments(hostAny(x), nil, func(a, _ any) { *dst = vm.Number(f(a, y.I)) })
		})
	case func(any, any) bool:
		return binaryHost(func(dst, x, y *Slot) {
			if a, ok := directHostAny(x); ok {
				if b, ok := directHostAny(y); ok {
					putBoolSlot(dst, f(a, b))
					return
				}
			}
			withArguments(hostAny(x), hostAny(y), func(a, b any) { *dst = vm.Boolean(f(a, b)) })
		})
	case func(any, any) int:
		return binaryHost(func(dst, x, y *Slot) {
			if a, ok := directHostAny(x); ok {
				if b, ok := directHostAny(y); ok {
					putIntSlot(dst, f(a, b))
					return
				}
			}
			withArguments(hostAny(x), hostAny(y), func(a, b any) { *dst = vm.Integer(f(a, b)) })
		})
	case func(any, any) any:
		return binaryHost(func(dst, x, y *Slot) {
			if a, ok := directHostAny(x); ok {
				if b, ok := directHostAny(y); ok {
					putAnySlot(dst, f(a, b))
					return
				}
			}
			withArguments(hostAny(x), hostAny(y), func(a, b any) { *dst = Slot{X: f(a, b)} })
		})
	case func(any, any) float64:
		return binaryHost(func(dst, x, y *Slot) {
			if a, ok := directHostAny(x); ok {
				if b, ok := directHostAny(y); ok {
					putFloatSlot(dst, f(a, b))
					return
				}
			}
			withArguments(hostAny(x), hostAny(y), func(a, b any) { *dst = vm.Number(f(a, b)) })
		})
	case func(any, int, any):
		return ternaryHost(func(_, x, y, z *Slot) {
			if a, ok := directHostAny(x); ok {
				if c, ok := directHostAny(z); ok {
					f(a, y.I, c)
					return
				}
			}
			withArguments(hostAny(x), hostAny(z), func(a, c any) { f(a, y.I, c) })
		})
	case func(any, int, int):
		return ternaryHost(func(_, x, y, z *Slot) {
			if a, ok := directHostAny(x); ok {
				f(a, y.I, z.I)
				return
			}
			withArguments(hostAny(x), nil, func(a, _ any) { f(a, y.I, z.I) })
		})
	case func(any, int, int) bool:
		return ternaryHost(func(dst, x, y, z *Slot) {
			if a, ok := directHostAny(x); ok {
				putBoolSlot(dst, f(a, y.I, z.I))
				return
			}
			withArguments(hostAny(x), nil, func(a, _ any) { *dst = vm.Boolean(f(a, y.I, z.I)) })
		})
	case func(any, int, float64) bool:
		return ternaryHost(func(dst, x, y, z *Slot) {
			if a, ok := directHostAny(x); ok {
				putBoolSlot(dst, f(a, y.I, z.F))
				return
			}
			withArguments(hostAny(x), nil, func(a, _ any) { *dst = vm.Boolean(f(a, y.I, z.F)) })
		})
	case func(any, any, int) bool:
		return ternaryHost(func(dst, x, y, z *Slot) {
			if a, ok := directHostAny(x); ok {
				if b, ok := directHostAny(y); ok {
					putBoolSlot(dst, f(a, b, z.I))
					return
				}
			}
			withArguments(hostAny(x), hostAny(y), func(a, b any) { *dst = vm.Boolean(f(a, b, z.I)) })
		})
	case func(any, int, any) bool:
		return ternaryHost(func(dst, x, y, z *Slot) {
			if a, ok := directHostAny(x); ok {
				if c, ok := directHostAny(z); ok {
					putBoolSlot(dst, f(a, y.I, c))
					return
				}
			}
			withArguments(hostAny(x), hostAny(z), func(a, c any) { *dst = vm.Boolean(f(a, y.I, c)) })
		})
	case func(any) any:
		h.Call = func(r []Slot, d, x, _ Reg) {
			if a, ok := directHostAny(&r[x]); ok {
				r[d] = Slot{X: f(a)}
				return
			}
			withArguments(hostAny(&r[x]), nil, func(a, _ any) { r[d] = Slot{X: f(a)} })
		}
	case func(any) (any, error):
		h.Call = func(r []Slot, d, x, _ Reg) {
			if a, ok := directHostAny(&r[x]); ok {
				r[d].X, r[d+1].X = f(a)
				return
			}
			withArguments(hostAny(&r[x]), nil, func(a, _ any) { r[d].X, r[d+1].X = f(a) })
		}
	case func(any, any) (any, error):
		h.Call = func(r []Slot, d, x, y Reg) {
			if a, ok := directHostAny(&r[x]); ok {
				if b, ok := directHostAny(&r[y]); ok {
					r[d].X, r[d+1].X = f(a, b)
					return
				}
			}
			withArguments(hostAny(&r[x]), hostAny(&r[y]), func(a, b any) { r[d].X, r[d+1].X = f(a, b) })
		}
	case func(...int) int:
		h.Call = variadicAdapter(f, vm.Integer)
	case func(...float64) float64:
		h.Call = variadicAdapter(f, vm.Number)
	case func(...bool) bool:
		h.Call = variadicAdapter(f, vm.Boolean)
	case func(...string) string:
		h.Call = variadicAdapter(f, vm.Str)
	case func(...any) error:
		h.Boxed = func(d []Slot, _, tail []any) { d[0].X = f(tail...) }
	case func(...any) string:
		h.Boxed = func(d []Slot, _, tail []any) { d[0] = vm.Str(f(tail...)) }
	case func(string, ...any) error:
		h.Boxed = func(d []Slot, args, tail []any) { d[0].X = f(args[0].(string), tail...) }
	case func(string, ...any) string:
		h.Boxed = func(d []Slot, args, tail []any) { d[0] = vm.Str(f(args[0].(string), tail...)) }
	case func(...any) (int, error):
		h.Boxed = func(d []Slot, _, tail []any) { d[0].I, d[1].X = f(tail...) }
	case func(string, ...any) (int, error):
		h.Boxed = func(d []Slot, args, tail []any) { d[0].I, d[1].X = f(args[0].(string), tail...) }
	case func():
		h.Binding = &hostBinding{voidFn: f}
		h.Call = func(r []Slot, d, x, y Reg) { f() }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, y Reg) { f() })
	case func() float64:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].F = f() }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, y Reg) { r[d] = vm.FloatWord(f()) })
	case func() int:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].I = f() }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, y Reg) { r[d] = vm.IntWord(f()) })
	case func() bool:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].B = f() }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, y Reg) { r[d] = vm.BoolWord(f()) })
	case func() string:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].Text = f() }
	case func(int):
		h.Call = func(r []Slot, d, x, y Reg) { f(r[x].I) }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, y Reg) { f(r[x].Int()) })
	case func(int) bool:
		h.Call = func(r []Slot, d, x, _ Reg) { r[d].B = f(r[x].I) }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, _ Reg) { r[d] = vm.BoolWord(f(r[x].Int())) })
	case func(int) float64:
		h.Call = func(r []Slot, d, x, _ Reg) { r[d].F = f(r[x].I) }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, _ Reg) { r[d] = vm.FloatWord(f(r[x].Int())) })
	case func(int) int:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].I = f(r[x].I) }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, y Reg) { r[d] = vm.IntWord(f(r[x].Int())) })
	case func(int, int) int:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].I = f(r[x].I, r[y].I) }
		h.Scalar = vm.BindWord(f)
	case func(int, int, int) int:
		h.Call = func(r []Slot, d, x, _ Reg) { r[d].I = f(r[x].I, r[x+1].I, r[x+2].I) }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, _ Reg) { r[d] = vm.IntWord(f(r[x].Int(), r[x+1].Int(), r[x+2].Int())) })
	case func(string) (int, error):
		h.Call = func(r []Slot, d, x, _ Reg) { r[d].I, r[d+1].X = f(r[x].Text) }
	case func(string) error:
		h.Call = func(r []Slot, d, x, _ Reg) { r[d].X = f(r[x].Text) }
	case func(int) (int, error):
		h.Call = func(r []Slot, d, x, _ Reg) {
			n, err := f(r[x].I)
			r[d].I, r[d+1].X = n, err
		}
	case func(int) (int, int):
		h.Call = func(r []Slot, d, x, _ Reg) { r[d].I, r[d+1].I = f(r[x].I) }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, _ Reg) {
			a, b := f(r[x].Int())
			r[d], r[d+1] = vm.IntWord(a), vm.IntWord(b)
		})
	case func(int, int) float64:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].F = f(r[x].I, r[y].I) }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, y Reg) { r[d] = vm.FloatWord(f(r[x].Int(), r[y].Int())) })
	case func(float64):
		h.Call = func(r []Slot, d, x, y Reg) { f(r[x].F) }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, y Reg) { f(r[x].Float()) })
	case func(float64) float64:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].F = f(r[x].F) }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, y Reg) { r[d] = vm.FloatWord(f(r[x].Float())) })
	case func(float64) bool:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].B = f(r[x].F) }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, y Reg) { r[d] = vm.BoolWord(f(r[x].Float())) })
	case func(float64, int) bool:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].B = f(r[x].F, r[y].I) }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, y Reg) { r[d] = vm.BoolWord(f(r[x].Float(), r[y].Int())) })
	case func(float64, float64):
		h.Call = func(r []Slot, d, x, y Reg) { f(r[x].F, r[y].F) }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, y Reg) { f(r[x].Float(), r[y].Float()) })
	case func(float64, float64) float64:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].F = f(r[x].F, r[y].F) }
		h.Scalar = vm.BindWord(f)
	case func(float64, float64) bool:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].B = f(r[x].F, r[y].F) }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, y Reg) { r[d] = vm.BoolWord(f(r[x].Float(), r[y].Float())) })
	case func(float64, float64) int:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].I = f(r[x].F, r[y].F) }
		h.Scalar = vm.BindWord(func(r []vm.Word, d, x, y Reg) { r[d] = vm.IntWord(f(r[x].Float(), r[y].Float())) })
	case func(string):
		h.Call = func(r []Slot, d, x, y Reg) { f(r[x].Text) }
	case func(string) string:
		h.Call = func(r []Slot, d, x, _ Reg) { r[d].Text = f(r[x].Text) }
	case func(string) (string, string):
		h.Call = func(r []Slot, d, x, _ Reg) { r[d].Text, r[d+1].Text = f(r[x].Text) }
	case func(string, string) bool:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].B = f(r[x].Text, r[y].Text) }
	case func(string, string) string:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].Text = f(r[x].Text, r[y].Text) }
	case func(string, int) string:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].Text = f(r[x].Text, r[y].I) }
	case func(string, string) (string, string, bool):
		h.Call = func(r []Slot, d, x, y Reg) { r[d].Text, r[d+1].Text, r[d+2].B = f(r[x].Text, r[y].Text) }
	case func([]string, string) string:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].Text = f(sliceOf[string](r[x].X), r[y].Text) }
	case func(string, string) []string:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].X = f(r[x].Text, r[y].Text) }
	case func(string) bool:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].B = f(r[x].Text) }
	case func(string) float64:
		h.Call = func(r []Slot, d, x, y Reg) { r[d].F = f(r[x].Text) }
	case func(string, float64):
		h.Call = func(r []Slot, d, x, y Reg) { f(r[x].Text, r[y].F) }
	}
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

// Keep primitive calls allocation-free. A script pointer needs one shared
// borrow scope, even when the other operand is a field of the same record.
func withArguments(a, b any, call func(any, any)) {
	if !needsBorrow(a) && !needsBorrow(b) {
		call(a, b)
		return
	}
	var n nativeValues
	args := [2]reflect.Value{reflectAny(a), reflectAny(b)}
	n.mustPrepare(args[:], nil)
	defer n.commit()
	call(args[0].Interface(), args[1].Interface())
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
}

// HostCallPlan adds the widths and adapter resolved at link time.
type HostCallPlan struct {
	HostCall
	In, Out    int
	ReturnsAny bool
	binding    *hostBinding
}

func (p HostCallPlan) local() bool { return !p.Table && p.Origin.Name == "" }

// Keep the registered signature in the image. Library adapters supply their
// own native signature and the builtin printers have no Go declaration.
func (h Host) CallSignature() string {
	if h.Origin.Private || h.Native == nil {
		return h.Origin.Signature
	}
	return NativeSignature(h.Native, false)
}

func (p *HostCallPlan) Bind(h Host) NativeCall {
	p.binding = h.Binding
	if sig := h.Native; sig != nil {
		p.In, p.Out = sig.NumIn(), sig.NumOut()
		p.ReturnsAny = p.Out == 1 && sig.Out(0) == reflect.TypeFor[any]()
	}
	if p.Boxed != nil {
		return p.Boxed.bind(h.Boxed)
	}
	return NativeCall{X: p.X, Y: p.Y, Invoke: h.Call, Scalar: h.Scalar}
}

func (f *Function) RecordAddress(r Reg, origin HostOrigin) {
	if f.addresses == nil {
		f.addresses = make(map[Reg]HostOrigin)
	}
	f.addresses[r] = origin
}
