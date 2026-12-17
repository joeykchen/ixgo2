package engine

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	hostabi "github.com/goplus/ixgo2/internal/host"
	"github.com/goplus/ixgo2/internal/vm"
)

type Bindings map[string]any

// Clone copies the symbol table and each SourcePackage so an extension can
// edit declarations independently. Native values and callbacks remain shared.
func (b Bindings) Clone() Bindings {
	out := maps.Clone(b)
	for name, value := range out {
		if files, ok := value.(SourcePackage); ok {
			out[name] = maps.Clone(files)
		}
	}
	return out
}

// LinkBinding routes direct selectors to Default and linked aliases to Target.
// Both bindings must have the same type. An ordinary binding serves both.
// With Default omitted, Target implements only explicit //go:linkname
// declarations. The package must still be provided and imported. Use
// DirectFunc for script records and private method receivers.
type LinkBinding struct{ Default, Target any }

// Yield binds a func() that suspends the current invocation. Resume continues
// at the instruction after the call, including when nested inside a helper.
type Yield struct{}

type Procedure struct {
	Signature reflect.Type
	Invoke    func(...any)
	MaxArgs   int
}

type NativeCall = vm.NativeCall
type adapter = vm.Adapter

// Control operations are compiler markers, never native process or goroutine exits.
type ControlOp Opcode

type LibraryError struct{ Err error }

type Decimal string

type FormatBinding struct{ Fn any }

type Host struct {
	Binding   *hostBinding
	Callback  *CallbackHost
	Origin    HostOrigin
	Native    reflect.Type
	ABI       bool
	Formatted bool
	Records   bool
	Boxed     boxedAdapter
	MaxArgs   int
	Call      adapter
	Scalar    vm.WordCall
}

func HostVariable(t reflect.Type) bool {
	return t != nil && t.Kind() == reflect.Pointer && t.Name() == "" && hostabi.Scalar(t.Elem())
}

// Procedures have no typed adapter. Check the exact types accepted by the
// boxed argument path during both compilation and bytecode loading.
func procedureArgument(t reflect.Type) bool {
	if t.Kind() == reflect.Slice && t.Name() == "" {
		return hostabi.Shared(t.Elem()) || t.Elem() == reflect.TypeFor[any]()
	}
	return hostabi.Shared(t) || t == reflect.TypeFor[any]() || t == reflect.TypeFor[error]() || t == reflect.TypeFor[Type]() || t == reflect.TypeFor[reflect.Type]()
}

func BindNative(name string, value any) (Host, error) {
	var h Host
	var t reflect.Type
	format, formatted := value.(FormatBinding)
	if formatted {
		value = format.Fn
	}
	switch v := value.(type) {
	case HostSpec:
		return bindABI(name, reflect.ValueOf(v.GoFunc), &v)
	case BuiltinOutput:
		if (name != "print" && name != "println") || v.invoke == nil {
			return Host{}, fmt.Errorf("invalid builtin output binding %q", name)
		}
		return Host{Origin: HostOrigin{Name: name, External: true}, Boxed: VoidAdapter(v.invoke), Records: v.records}, nil
	case Procedure:
		t = v.Signature
		if t == nil || t.Kind() != reflect.Func || t.NumOut() != 0 || v.Invoke == nil || v.MaxArgs < 0 {
			return Host{}, fmt.Errorf("%s: expected a void procedure with a callback", name)
		}
		for i := range t.NumIn() {
			arg := t.In(i)
			if t.IsVariadic() && i == t.NumIn()-1 {
				arg = arg.Elem()
			}
			if !procedureArgument(arg) {
				return Host{}, fmt.Errorf("%s: unsupported host type %v", name, t.In(i))
			}
		}
		h = Host{Boxed: VoidAdapter(v.Invoke), MaxArgs: v.MaxArgs}
	default:
		rv := reflect.ValueOf(value)
		if rv.Kind() != reflect.Func || rv.IsNil() {
			return Host{}, fmt.Errorf("%s: unsupported or nil host function %T", name, value)
		}
		h = Adapt(value)
		if h.Call == nil && h.Boxed == nil {
			return bindABI(name, rv, nil)
		}
		t = rv.Type()
	}
	h.Native = t
	h.Formatted = formatted
	h.Origin = HostOrigin{Name: name, External: true}
	return h, nil
}

func (h Host) CanWrap() bool { return h.Call != nil || h.Callback != nil }

// The host ABI accepts only native scalar storage, flat records and a
// restricted set of containers. Select their VM slots after validation,
// without building compiler descriptors for arbitrary script types.
func hostKind(t reflect.Type) Kind {
	switch t.Kind() {
	case reflect.Func:
		return Callable
	case reflect.Pointer:
		return PointerKind
	case reflect.Struct:
		return Structure
	case reflect.Interface:
		if t == reflect.TypeFor[error]() {
			return ErrorKind
		}
		if t.NumMethod() == 0 {
			return AnyKind
		}
		return InterfaceKind
	case reflect.Array:
		return ArrayOf(hostScalar(t.Elem()), int64(t.Len()))
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Slice {
			return ReferenceSlice
		}
		return hostKind(t.Elem()).ArrayOps().Slice
	case reflect.Map:
		return hostScalar(t.Key())<<8 | hostKind(t.Elem())
	case reflect.Chan:
		return ChannelType(hostScalar(t.Elem()), t.ChanDir())
	}
	return hostScalar(t)
}

func layoutFor(t reflect.Type, mode hostabi.Mode) (*hostLayout, error) {
	p := hostLayout{typ: t, in: make([]Kind, t.NumIn()), out: make([]Kind, t.NumOut())}
	// A callback parks its caller. Returned functions require a direct result window.
	slots := func(input bool, kinds []Kind, at func(int) reflect.Type, functions *map[int]*hostLayout) error {
		allowFuncs := input && mode != hostabi.Callback || !input && mode != hostabi.Static && len(p.callbacks) == 0
		for i := range kinds {
			arg := at(i)
			if allowFuncs && arg.Kind() == reflect.Func && arg.PkgPath() == "" {
				nested, err := layoutFor(arg, hostabi.Callback)
				if err != nil {
					return err
				}
				if *functions == nil {
					*functions = make(map[int]*hostLayout)
				}
				(*functions)[i] = nested
			} else if !mode.Accepts(arg, input) || arg.Kind() == reflect.Array && int64(arg.Len()) > ArrayLimit(arg.Elem().Kind() == reflect.Uint8) {
				return fmt.Errorf("unsupported host type %v", arg)
			}
			kinds[i] = hostKind(arg)
		}
		return nil
	}
	if err := slots(true, p.in, t.In, &p.callbacks); err != nil {
		return nil, err
	}
	if err := slots(false, p.out, t.Out, &p.functions); err != nil {
		return nil, err
	}
	// A callback may reenter the script before borrowed values are stored.
	if len(p.callbacks) > 0 && slices.ContainsFunc(p.in, func(k Kind) bool { return k.ScriptOnly() && k != PointerKind && k != Structure }) {
		return nil, fmt.Errorf("borrowed host arguments cannot be combined with callbacks")
	}

	p.exchange = max(1, len(p.out))
	for _, cb := range p.callbacks {
		p.exchange = max(p.exchange, len(cb.out))
	}
	return &p, nil
}

// Bytecode stores two distinct identities. Host calls use the spelling
// of an unnamed Go declaration. Callback keys ignore parameter names,
// preserve named types and give variadic signatures their own prefix.
func NativeSignature(fn reflect.Type, key bool) string {
	var b strings.Builder
	var add func(reflect.Type)
	var signature func(reflect.Type)
	signature = func(t reflect.Type) {
		b.WriteString("func")
		if key && t.IsVariadic() {
			b.WriteString("...")
		}
		tuple := func(n int, at func(int) reflect.Type, variadic bool) {
			b.WriteByte('(')
			for i := range n {
				if i > 0 && !key {
					b.WriteString(", ")
				}
				typ := at(i)
				if !key && variadic && i == n-1 {
					b.WriteString("...")
					typ = typ.Elem()
				}
				add(typ)
				if key {
					b.WriteByte(',')
				}
			}
			b.WriteByte(')')
		}
		tuple(t.NumIn(), t.In, t.IsVariadic())
		if key {
			tuple(t.NumOut(), t.Out, false)
		} else if t.NumOut() > 0 {
			b.WriteByte(' ')
			if t.NumOut() == 1 {
				add(t.Out(0))
			} else {
				tuple(t.NumOut(), t.Out, false)
			}
		}
	}
	add = func(t reflect.Type) {
		switch {
		case t == reflect.TypeFor[any]():
			if key {
				b.WriteString("interface{}")
			} else {
				b.WriteString("any")
			}
		case t == reflect.TypeFor[Type]():
			b.WriteString("reflect.Type")
		case t.PkgPath() != "":
			b.WriteString(t.PkgPath())
			b.WriteByte('.')
			b.WriteString(t.Name())
		case t.Kind() == reflect.Func:
			signature(t)
		case t.Kind() == reflect.Map:
			b.WriteString("map[")
			add(t.Key())
			b.WriteByte(']')
			add(t.Elem())
		case t.Kind() == reflect.Slice:
			b.WriteString("[]")
			add(t.Elem())
		case t.Kind() == reflect.Pointer:
			b.WriteByte('*')
			add(t.Elem())
		case t.Kind() == reflect.Chan && key:
			fmt.Fprintf(&b, "chan%d ", reflect.BothDir-t.ChanDir())
			add(t.Elem())
		default:
			b.WriteString(t.String())
		}
	}
	signature(fn)
	return b.String()
}
