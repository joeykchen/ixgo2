package host

import (
	"fmt"
	"go/token"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// MethodName keeps one bytecode spelling per receiver. Parenthesized
// receivers can include a package path that itself contains dots.
func MethodName(name string) string {
	end := strings.LastIndexByte(name, '.')
	if end <= 0 || name[end-1] != ')' {
		return name
	}
	recv, method := name[:end-1], name[end:]
	if full, ok := strings.CutPrefix(recv, "("); ok {
		full, ptr := strings.CutPrefix(full, "*")
		split := strings.LastIndexByte(full, '.')
		if split <= 0 || strings.ContainsAny(full, "()*") {
			return name
		}
		if ptr {
			return full[:split+1] + "(*" + full[split+1:] + ")" + method
		}
		return full + method
	}
	if i := strings.LastIndex(recv, ".("); i > 0 && token.IsIdentifier(recv[i+2:]) {
		return recv[:i+1] + recv[i+2:] + method
	}
	return name
}

// NormalizeMethods canonicalizes only bindings of the direct method type M.
// Reject duplicate spellings to keep selection independent of map order.
func NormalizeMethods[M any](b map[string]any) (map[string]any, error) {
	var out map[string]any
	for key, v := range b {
		if _, ok := v.(M); !ok {
			continue
		}
		name := MethodName(key)
		if name == key {
			continue
		}
		if out == nil {
			out = maps.Clone(b)
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("duplicate direct method binding %q (also spelled %q)", name, key)
		}
		out[name] = v
		delete(out, key)
	}
	if out == nil {
		return b, nil
	}
	return out, nil
}

// MethodKey resolves a reference against normalized bindings. A binding of
// another kind owns its literal name, even if it looks like a method alias.
func MethodKey[M any](bindings map[string]any, name string) string {
	if _, exists := bindings[name]; exists {
		return name
	}
	canonical := MethodName(name)
	if _, ok := bindings[canonical].(M); ok {
		return canonical
	}
	return name
}

func SplitMethod(name string) (path, selector string) {
	end := strings.LastIndexByte(name, '.')
	if end > 0 {
		if split := strings.LastIndexByte(name[:end], '.'); split > 0 {
			return name[:split], name[split+1:]
		}
	}
	return "", ""
}

func IsStructFactory(v any) bool {
	t := reflect.TypeOf(v)
	return t != nil && t.Kind() == reflect.Func && t.NumIn() == 0 && t.NumOut() == 1 &&
		t.Out(0).Kind() == reflect.Pointer && t.Out(0).Elem().Kind() == reflect.Struct
}

// TableSignature removes a matching defined name from a function field.
func TableSignature(t reflect.Type, name, path string) reflect.Type {
	if t.Kind() != reflect.Func || t.IsVariadic() || t.Name() != name {
		return nil
	}
	if name != "" {
		// reflect.FuncOf rejects more than 128 input and result slots.
		if t.PkgPath() != path || t.NumIn()+t.NumOut() > 128 {
			return nil
		}
		t = reflect.FuncOf(slices.Collect(t.Ins()), slices.Collect(t.Outs()), false)
	}
	return t
}

// Recompute the permitted set on reload using the current host registrations.
// The synthetic name cannot collide with a Go identifier.
func ContractMethods(b map[string]any) map[string]reflect.Method {
	interfaces := contractTypes(b, func(t reflect.Type) bool {
		return t.Kind() == reflect.Interface && t.NumMethod() > 0 && t.PkgPath() != ""
	})
	if len(interfaces) == 0 {
		return nil
	}
	out := make(map[string]reflect.Method)
	for _, t := range contractTypes(b, func(t reflect.Type) bool {
		return t.Kind() == reflect.Struct && Reflected.Accepts(t, true)
	}) {
		ptr := reflect.PointerTo(t)
		for _, iface := range interfaces {
			if !ptr.Implements(iface) {
				continue
			}
			for f := range iface.Methods() {
				method, ok := contractMethod(t, ptr, f.Name)
				if ok && method.IsExported() {
					key := "#" + t.PkgPath() + "." + t.Name() + "." + f.Name
					out[key] = method
				}
			}
		}
	}
	return out
}

func contractTypes(b map[string]any, include func(reflect.Type) bool) []reflect.Type {
	var types []reflect.Type
	for _, v := range b {
		t, ok := v.(reflect.Type)
		if ok && include(t) {
			types = append(types, t)
		}
	}
	return types
}

func contractMethod(value, pointer reflect.Type, name string) (reflect.Method, bool) {
	if method, ok := value.MethodByName(name); ok {
		return method, true
	}
	return pointer.MethodByName(name)
}
