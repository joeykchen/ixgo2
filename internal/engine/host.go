package engine

import (
	"fmt"
	"maps"
	"reflect"

	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/vm"
)

type Bindings map[string]any

// Clone copies the symbol table and each SourcePackage so an extension can
// edit declarations independently. Native values and callbacks remain shared.
func (b Bindings) Clone() Bindings {
	out := maps.Clone(b)
	for name, value := range out {
		switch v := value.(type) {
		case SourcePackage:
			out[name] = maps.Clone(v)
		case hostabi.ValueType:
			if v.Declaration != nil {
				out[name] = v.Clone()
			}
		case hostabi.NativeHandle:
			out[name] = v.Clone()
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

type LibraryError struct{ Err error }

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

func BindNative(name string, value any) (Host, error) {
	var h Host
	var t reflect.Type
	format, formatted := value.(FormatBinding)
	if formatted {
		value = format.Fn
	}
	switch v := value.(type) {
	case ValueMethod:
		h, err := BindNative(name, v.fn)
		if err == nil && h.Binding != nil {
			h.Binding.update = v.update
			h.Binding.mirror = v.mirror
		}
		return h, err
	case HostSpec:
		if !v.Direct || v.Invoke != nil || v.InvokeWithContext != nil {
			return bindABI(name, reflect.ValueOf(v.GoFunc), &v)
		}
		h = Adapt(v.GoFunc)
		if v.Async || v.Effect > EffectMutatesReceiver || !h.Scalar.Valid() || reflect.ValueOf(v.GoFunc).IsNil() {
			return Host{}, fmt.Errorf("%s: invalid direct host spec", name)
		}
		t = reflect.TypeOf(v.GoFunc)
	case InstanceBinding:
		if rv := reflect.ValueOf(v); rv.Kind() == reflect.Pointer && rv.IsNil() {
			return Host{}, fmt.Errorf("%s: nil instance function", name)
		}
		t, h.Binding = v.instanceBinding()
		if h.Binding == nil || h.Binding.local == nil {
			return Host{}, fmt.Errorf("%s: expected a non-nil instance function with a direct native adapter", name)
		}
		h.Call = h.Binding.local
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
			if !hostabi.ProcedureArgument(arg, reflect.TypeFor[Type]()) {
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
		t = adaptedNativeType(value, rv.Type())
	}
	h.Native = t
	h.Formatted = formatted
	h.Origin = HostOrigin{Name: name, External: true}
	return h, nil
}

// Typed scalar adapters keep their named Go value for invocation while their
// script-facing signature uses the built-in ABI spelling. This lets generated
// source wrappers continue to pass int, int64, bool, float64 or string slots.
func adaptedNativeType(value any, typ reflect.Type) reflect.Type {
	if _, ok := value.(interface{ hostScalarSet(any, *Slot) }); ok && typ.NumIn() == 2 {
		return reflect.FuncOf([]reflect.Type{typ.In(0), hostScalarABITypeFor(typ.In(1))}, nil, false)
	}
	if _, ok := value.(interface{ hostScalarSlot(any) Slot }); ok && typ.NumOut() == 1 {
		return reflect.FuncOf([]reflect.Type{typ.In(0)}, []reflect.Type{hostScalarABITypeFor(typ.Out(0))}, false)
	}
	return typ
}

func hostScalarABITypeFor(typ reflect.Type) reflect.Type {
	switch typ.Kind() {
	case reflect.Int:
		return reflect.TypeFor[int]()
	case reflect.Int64:
		return reflect.TypeFor[int64]()
	case reflect.Bool:
		return reflect.TypeFor[bool]()
	case reflect.Float64:
		return reflect.TypeFor[float64]()
	case reflect.String:
		return reflect.TypeFor[string]()
	default:
		return typ
	}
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

// Slot layout limits belong to the VM, including the larger byte-array limit.
func hostSlot(t reflect.Type) (Kind, bool) {
	if t.Kind() == reflect.Array && !hostArrayFits(t.Elem(), int64(t.Len())) {
		return Void, false
	}
	return hostKind(t), true
}

func hostArrayFits(elem reflect.Type, length int64) bool {
	return length <= ArrayLimit(elem.Kind() == reflect.Uint8)
}

func NativeSignature(fn reflect.Type, format hostabi.SignatureFormat) string {
	return hostabi.NativeSignature(fn, reflect.TypeFor[Type](), format)
}
