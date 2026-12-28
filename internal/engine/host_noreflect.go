//go:build ixgo2_noreflect

package engine

import "reflect"

func reflectedTable(reflect.Value) func() reflect.Value { return nil }

func reflectInvoker(reflect.Value, *hostLayout) HostInvoker { return nil }

func ContractMethods(Bindings) map[string]reflect.Method { return nil }

const nativeMethods = false

func nativeMethodCount(reflect.Type) int { return 0 }

func nativeMethodAt(reflect.Type, int) reflect.Method { return reflect.Method{} }

func nativeMethodByName(reflect.Type, string) (reflect.Method, bool) {
	return reflect.Method{}, false
}

func (i *Instance) nativeTypeMethod(reflect.Method) Slot { return Slot{} }
