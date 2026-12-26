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
	Reflected
)

// Scalar accepts exact built-ins only. Named types require a declaration.
func Scalar(t reflect.Type) bool { return unnamedScalar(t) }

func unnamedScalar(t reflect.Type) bool { return t.PkgPath() == "" && scalarKind(t.Kind()) }

func scalarKind(k reflect.Kind) bool {
	if strconv.IntSize < 64 && (k == reflect.Int64 || k == reflect.Uint64) {
		return false
	}
	return k == reflect.String || k >= reflect.Bool && k <= reflect.Complex128
}

// Shared reports whether maps and channels use native Go storage for t.
func Shared(t reflect.Type) bool {
	switch t {
	case reflect.TypeFor[int](), reflect.TypeFor[float64](), reflect.TypeFor[bool](), reflect.TypeFor[string]():
		return true
	}
	return false
}

func sharedValue(t reflect.Type) bool { return Shared(t) || t == reflect.TypeFor[any]() }

// ProcedureArgument checks the boxed path shared by compilation and reload.
// Error and type descriptors are accepted individually, but not in slices.
func ProcedureArgument(t, scriptType reflect.Type) bool {
	if t.Kind() == reflect.Slice && t.Name() == "" {
		return sharedValue(t.Elem())
	}
	return sharedValue(t) || t == reflect.TypeFor[error]() || t == scriptType || t == reflect.TypeFor[reflect.Type]()
}

func sequenceElem(t reflect.Type) bool {
	return unnamedScalar(t) && t.Kind() != reflect.Complex64 && t.Kind() != reflect.Complex128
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
		return m != Static && m.named(t, input)
	}
	borrow := input && m == Reflected
	switch t.Kind() {
	case reflect.Array:
		return sequenceElem(t.Elem())
	case reflect.Slice:
		return acceptsSlice(t, borrow)
	case reflect.Map:
		return acceptsMap(t, borrow)
	case reflect.Pointer:
		return (m == Reflected || m == Callback && input) && Scalar(t.Elem())
	case reflect.Chan:
		return m == Reflected && Shared(t.Elem())
	case reflect.Interface:
		return t == reflect.TypeFor[any]() || t == reflect.TypeFor[error]()
	default:
		return Scalar(t)
	}
}

func acceptsSlice(t reflect.Type, borrow bool) bool {
	return t.Elem() == reflect.TypeFor[any]() || scalarSlice(t) || borrow && scalarSlice(t.Elem())
}

func acceptsMap(t reflect.Type, borrow bool) bool {
	k, v := t.Key(), t.Elem()
	if Shared(k) && sharedValue(v) {
		return true
	}
	// Write-back compares keys. A NaN cannot be looked up again.
	return borrow && sequenceElem(k) && k.Kind() != reflect.Float32 && k.Kind() != reflect.Float64 && (scalarSlice(v) || v == reflect.TypeFor[any]())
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
