package host

import (
	"go/token"
	"reflect"
	"strconv"
)

// Mode specifies which conversions can run for a parameter or result.
type Mode uint8

const (
	Callback Mode = iota
	Static
	StaticReadOnly // synchronous adapter with read-only access to maps of slices
	Reflected
)

var (
	anyType     = reflect.TypeFor[any]()
	errorType   = reflect.TypeFor[error]()
	reflectType = reflect.TypeFor[reflect.Type]()
)

func (m Mode) static() bool { return m == Static || m == StaticReadOnly }

// Scalar accepts exact built-ins only. Named types require a declaration.
func Scalar(t reflect.Type) bool { return t.PkgPath() == "" && scalarKind(t.Kind()) }

func scalarKind(k reflect.Kind) bool {
	if strconv.IntSize < 64 && (k == reflect.Int64 || k == reflect.Uint64) {
		return false
	}
	return scalarData(k)
}

// The native call ABI can be narrower than a record's scalar layout.
func scalarData(k reflect.Kind) bool {
	return k == reflect.String || k >= reflect.Bool && k <= reflect.Complex128
}

// Shared reports whether maps and channels use native Go storage for t.
func Shared(t reflect.Type) bool { return sharedType(t, false) }

// SharedValue also accepts any as a payload, but not as a native map key.
func SharedValue(t reflect.Type) bool { return sharedType(t, true) }

func sharedType(t reflect.Type, allowAny bool) bool {
	if allowAny && t == anyType {
		return true
	}
	switch t {
	case reflect.TypeFor[int](), reflect.TypeFor[float64](), reflect.TypeFor[bool](), reflect.TypeFor[string]():
		return true
	}
	return false
}

// ProcedureArgument checks the boxed path shared by compilation and reload.
// Error and type descriptors are accepted individually, but not in slices.
func ProcedureArgument(t, scriptType reflect.Type) bool {
	if t.Kind() == reflect.Slice && t.Name() == "" {
		return SharedValue(t.Elem())
	}
	return SharedValue(t) || t == errorType || t == scriptType || t == reflectType
}

func sequenceElem(t reflect.Type) bool {
	return Scalar(t) && t.Kind() != reflect.Complex64 && t.Kind() != reflect.Complex128
}

func scalarSlice(t reflect.Type) bool {
	return t.Kind() == reflect.Slice && t.PkgPath() == "" && sequenceElem(t.Elem())
}

func namedHostType(t reflect.Type) bool {
	return t.PkgPath() != "" || t.Kind() == reflect.Pointer && t.Elem().PkgPath() != ""
}

// Accepts checks a non-function value. Only reflected calls may borrow
// mutable containers, and only as inputs. Storage limits are caller policy.
func (m Mode) Accepts(t reflect.Type, input bool) bool {
	if namedHostType(t) {
		if m.static() {
			return t.Kind() != reflect.Pointer && t.Kind() != reflect.Struct && t.Kind() != reflect.Interface && scalarKind(t.Kind())
		}
		return m.named(t, input)
	}
	switch t.Kind() {
	case reflect.Array:
		return sequenceElem(t.Elem())
	case reflect.Slice:
		return acceptsSlice(t, input && m == Reflected)
	case reflect.Map:
		return m.acceptsMap(t, input)
	case reflect.Pointer:
		return (m == Reflected || m == Callback && input) && Scalar(t.Elem())
	case reflect.Chan:
		return m == Reflected && Shared(t.Elem())
	case reflect.Interface:
		return t == anyType || t == errorType
	default:
		return Scalar(t)
	}
}

func acceptsSlice(t reflect.Type, borrow bool) bool {
	return t.Elem() == anyType || scalarSlice(t) || borrow && scalarSlice(t.Elem())
}

func (m Mode) acceptsMap(t reflect.Type, input bool) bool {
	k, v := t.Key(), t.Elem()
	if Shared(k) && SharedValue(v) {
		return true
	}
	if !input || !sequenceElem(k) {
		return false
	}
	if m == StaticReadOnly {
		return scalarSlice(v)
	}
	// Write-back compares keys. A NaN cannot be looked up again.
	return m == Reflected && k.Kind() != reflect.Float32 && k.Kind() != reflect.Float64 && (scalarSlice(v) || v == anyType)
}

func (m Mode) named(t reflect.Type, input bool) bool {
	ptr := t.Kind() == reflect.Pointer
	if ptr {
		if m != Reflected {
			return false
		}
		t = t.Elem()
	}
	if t.PkgPath() == "" || !token.IsExported(t.Name()) {
		return false
	}
	switch t.Kind() {
	case reflect.Struct:
		for f := range t.Fields() {
			if !f.IsExported() || f.Anonymous || !Scalar(f.Type) {
				return false
			}
		}
		return true
	case reflect.Interface:
		return !ptr && input && m == Reflected && t.NumMethod() > 0
	default:
		return !ptr && scalarKind(t.Kind())
	}
}

func IsVariable(t reflect.Type) bool {
	return t != nil && t.Kind() == reflect.Pointer && t.Name() == "" && Scalar(t.Elem())
}
