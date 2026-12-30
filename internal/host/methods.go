package host

import (
	"fmt"
	"go/token"
	"reflect"
	"slices"
	"strings"
)

// MethodSelector splits the package-local T.M or (*T).M form. Source
// links can name private methods. Direct bindings require exported ones.
func MethodSelector(selector string) (recv, method string, pointer bool) {
	recv, method, _ = strings.Cut(selector, ".")
	if strings.HasPrefix(recv, "(*") && strings.HasSuffix(recv, ")") {
		pointer, recv = true, recv[2:len(recv)-1]
	}
	return
}

// MethodReceiver accepts path.T.M and path.(*T).M. Receiver types may
// be unexported, but the method must be exported.
func MethodReceiver(name string) (pointer, valid bool) {
	_, selector := SplitMethod(name)
	recv, method, pointer := MethodSelector(selector)
	return pointer, recv != "_" && token.IsIdentifier(recv) && token.IsIdentifier(method) && token.IsExported(method)
}

func CheckMethod(name string) error {
	if _, valid := MethodReceiver(name); !valid {
		return fmt.Errorf("invalid method binding %q", name)
	}
	return nil
}

// CheckMethods leaves ordinary binding names untouched.
func CheckMethods[M any](bindings map[string]any) error {
	for name, v := range bindings {
		if _, ok := v.(M); ok {
			if err := CheckMethod(name); err != nil {
				return err
			}
		}
	}
	return nil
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
	// Multiple binding names can refer to the same interface or record.
	interfaces := make(map[reflect.Type]bool)
	for _, v := range b {
		t, ok := v.(reflect.Type)
		if ok && t.Kind() == reflect.Interface && t.NumMethod() > 0 && t.PkgPath() != "" {
			interfaces[t] = true
		}
	}
	if len(interfaces) == 0 {
		return nil
	}
	out := make(map[string]reflect.Method)
	seen := make(map[reflect.Type]bool)
	for _, v := range b {
		t, ok := v.(reflect.Type)
		if !ok || t.Kind() != reflect.Struct || seen[t] {
			continue
		}
		seen[t] = true
		ptr := reflect.PointerTo(t)
		if ptr.NumMethod() == 0 || !Reflected.Accepts(t, true) {
			continue
		}
		for iface := range interfaces {
			if !ptr.Implements(iface) {
				continue
			}
			for i := range iface.NumMethod() {
				name := iface.Method(i).Name
				method, ok := contractMethod(t, ptr, name)
				if ok && method.IsExported() {
					key := "#" + t.PkgPath() + "." + t.Name() + "." + name
					out[key] = method
				}
			}
		}
	}
	return out
}

func contractMethod(value, pointer reflect.Type, name string) (reflect.Method, bool) {
	if method, ok := value.MethodByName(name); ok {
		return method, true
	}
	return pointer.MethodByName(name)
}
