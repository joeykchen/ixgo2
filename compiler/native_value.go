package compiler

import (
	"fmt"
	"go/types"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Hide a mutating adapter's last result and rewrap a single opaque
// result. Neither operation changes the player's host ABI.
func (t nativeTarget) results(pkg *types.Package, layouts map[string]nativeType, results *types.Tuple) (*types.Tuple, error) {
	if method := t.value; method != nil && method.Writeback {
		n := results.Len()
		if !method.Pointer || n == 0 || !isNativeHandle(results.At(n-1)) {
			return nil, fmt.Errorf("writeback requires a pointer receiver and final any result")
		}
		results = types.NewTuple(slices.Collect(results.Variables())[:n-1]...)
	}
	if name := t.resultType(); name != "" {
		if results.Len() != 1 || !isNativeHandle(results.At(0)) || layouts[name].value == nil {
			return nil, fmt.Errorf("cannot wrap result as %s", name)
		}
		value := pkg.Scope().Lookup(name)
		results = types.NewTuple(types.NewVar(value.Pos(), pkg, "", value.Type()))
	}
	return results, nil
}

func (t nativeTarget) resultType() string {
	if t.value != nil {
		return t.value.Result
	}
	return t.set.Result
}

// A wrapped value stores its payload in its first field. Retain the pointer
// through writeback, including when a field has a live host observer.
func (b *emitter) valueBody(m *types.Func, target nativeTarget, result engine.Reg) {
	pos, spec, host := m.Pos(), target.value, b.hosts[target.adapter]
	sig := m.Signature()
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
	b.nativeArgs(m, spec.Unwrap, nil, args, width)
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
}

func nativeConversion(sig *types.Signature) bool {
	return sig.TypeParams().Len() == 0 &&
		sig.Params().Len() == 1 && isNativeHandle(sig.Params().At(0)) &&
		sig.Results().Len() == 1 && isNativeHandle(sig.Results().At(0))
}

// The receiver has already been resolved. Convert any arguments in source
// order and keep the original register window for handle methods.
func (b *emitter) nativeArgs(m *types.Func, conversion string, inputs []string, args engine.Reg, width int) {
	pos, sig := m.Pos(), m.Signature()
	var unwrap engine.Reg
	if conversion != "" {
		fn, ok := m.Pkg().Scope().Lookup(conversion).(*types.Func)
		if !ok || !nativeConversion(fn.Signature()) {
			b.fail(pos, "invalid value conversion %s", conversion)
		}
		unwrap, ok = b.scriptFunction(fn)
		if !ok {
			b.fail(pos, "missing value conversion %s", conversion)
		}
	}
	for j := 1; j < width; j++ {
		src := engine.Reg(j)
		param := sig.Params().At(j - 1)
		projected := j <= len(inputs) && inputs[j-1] != ""
		// A record has a statically known accessor. A projected interface
		// may be nil, so it must go through the package conversion.
		if cb, ok := param.Type().(*types.Signature); ok && projected {
			b.nativeCallback(m, src, cb)
		} else if projected && !types.IsInterface(param.Type()) {
			b.emit(pos, engine.OpCall, args+src, b.nativeAccessor(m, param.Type()), src)
		} else if conversion != "" && (projected || isNativeHandle(param)) {
			b.emit(pos, engine.OpCall, args+src, unwrap, src)
		} else if args != 0 {
			b.move(pos, args+src, src, b.f.Params[j])
		}
	}
}

// Keep the original host ABI. A retained callback checks the same interface
// assertions as a synchronous call and preserves nil arguments unchanged.
func (b *emitter) nativeCallback(m *types.Func, src engine.Reg, projected *types.Signature) {
	pos := m.Pos()
	host := b.hosts[b.handleMethods[m].adapter]
	abi := types.Unalias(host.signature.Params().At(int(src)).Type()).(*types.Signature)
	_, child := b.methodFrame(pos, m.Name()+".callback", abi, nil)
	child.f.SignatureID = b.typeID(abi)
	cell, fn := child.alloc(pos), child.alloc(pos)
	child.f.Captures = []engine.Capture{{Dst: cell}}
	child.readCell(pos, fn, cell)
	test := child.alloc(pos)
	for i := range abi.Params().Len() {
		param := abi.Params().At(i)
		if !isNativeHandle(param) {
			continue
		}
		arg := engine.Reg(i)
		target := child.descriptor(pos, projected.Params().At(i).Type())
		site := child.literal(pos, engine.Slot{X: engine.AssertionSite{Target: target, From: child.displayName(types.Unalias(param.Type()))}})
		child.emit(pos, engine.OpNilRef, test, arg, 0)
		nilArg := child.emit(pos, vm.True, 0, test, 0)
		child.emit(pos, engine.OpAssert, arg, arg, site)
		child.patch(nilArg)
	}
	child.returnCall(pos, engine.OpIndirect, fn, 0)
	b.captureCallable(pos, child.f, src)
}
