//go:build ixgo2_noreflect

package engine

import "reflect"

func reflectInvoker(reflect.Value, *hostLayout) HostInvoker { return nil }

func ContractMethods(Bindings) map[string]reflect.Method { return nil }

const nativeMethods = false
