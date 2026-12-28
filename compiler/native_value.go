package compiler

import (
	"fmt"
	"go/types"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/runtime"
)

// Hide a mutating adapter's last result and rewrap an opaque result
// in its local script type. Neither changes the player's native ABI.
func valueResults(pkg *types.Package, layouts map[string]nativeType, method *runtime.NativeMethod, results *types.Tuple) (*types.Tuple, error) {
	if method.Writeback {
		n := results.Len()
		if !method.Pointer || n == 0 || !isNativeHandle(results.At(n-1)) {
			return nil, fmt.Errorf("writeback requires a pointer receiver and final any result")
		}
		results = types.NewTuple(slices.Collect(results.Variables())[:n-1]...)
	}
	if method.Result != "" {
		if results.Len() != 1 || !isNativeHandle(results.At(0)) || layouts[method.Result].value == nil {
			return nil, fmt.Errorf("cannot wrap result as %s", method.Result)
		}
		value := pkg.Scope().Lookup(method.Result)
		results = types.NewTuple(types.NewVar(value.Pos(), pkg, "", value.Type()))
	}
	return results, nil
}

// A wrapped value stores its payload in its first field. Retain the pointer
// through writeback, including when a field has a live host observer.
func (b *emitter) valueBody(m *types.Func, target nativeTarget) {
	pos, spec, host := m.Pos(), target.value, b.hosts[target.adapter]
	sig := m.Signature()
	// Public results and the optional writeback form one host result
	// window. A wrapped result needs a separate script record.
	result := b.reserve(pos, host.signature.Results().Len())
	dst := result
	if spec.Result != "" {
		dst = b.alloc(pos)
		b.zero(pos, dst, sig.Results().At(0).Type())
	}
	n := len(b.f.Params)
	// One extra argument can be addressed directly by the host call.
	width := n
	if n == 2 && spec.Unwrap == "" {
		width = 1
	}
	args := b.reserve(pos, width)
	if spec.Pointer {
		b.emit(pos, engine.OpReadRef, args, 0, 1)
	} else {
		b.emit(pos, engine.OpGetField, args, 0, 0)
	}
	b.nativeArgs(m, spec.Unwrap, args, width)
	plan := engine.HostCall{X: args}
	if width < n {
		plan.Y = 1
	} else if n == 2 {
		plan.Y = args + 1
	}
	b.boundCall(pos, result, plan, host)
	if spec.Writeback {
		b.emit(pos, engine.OpWriteRef, 0, 1, result+engine.Reg(sig.Results().Len()))
	}
	if spec.Result != "" {
		b.emit(pos, engine.OpInitField, dst, 0, result)
	}
	b.f.BodyEnd = b.pc()
	b.finishWithResult(pos, dst)
}

// The receiver has already been resolved. Convert any arguments in source
// order and keep the original register window for handle methods.
func (b *emitter) nativeArgs(m *types.Func, conversion string, args engine.Reg, width int) {
	pos, sig := m.Pos(), m.Signature()
	var unwrap engine.Reg
	if conversion != "" {
		fn, ok := m.Pkg().Scope().Lookup(conversion).(*types.Func)
		if !ok || fn.Signature().TypeParams().Len() != 0 || fn.Signature().Params().Len() != 1 || !isNativeHandle(fn.Signature().Params().At(0)) ||
			fn.Signature().Results().Len() != 1 || !isNativeHandle(fn.Signature().Results().At(0)) {
			b.fail(pos, "invalid value conversion %s", conversion)
		}
		unwrap, ok = b.scriptFunction(fn)
		if !ok {
			b.fail(pos, "missing value conversion %s", conversion)
		}
	}
	for j := 1; j < width; j++ {
		src := engine.Reg(j)
		if conversion != "" && isNativeHandle(sig.Params().At(j-1)) {
			b.emit(pos, engine.OpCall, args+src, unwrap, src)
		} else if args != 0 {
			b.move(pos, args+src, src, b.f.Params[j])
		}
	}
}
