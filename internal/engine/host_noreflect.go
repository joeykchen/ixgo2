//go:build ixgo2_noreflect

package engine

import "reflect"

func reflectInvoker(reflect.Value, *hostLayout) HostInvoker { return nil }

func ContractMethods(Bindings) map[string]reflect.Method { return nil }

func nativeMethodAt(t reflect.Type, n int) reflect.Method {
	panic("reflect: native methods unavailable")
}
func nativeMethodNamed(t reflect.Type, name string) (reflect.Method, bool) {
	return reflect.Method{}, false
}
