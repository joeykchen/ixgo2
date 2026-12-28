package compiler

import (
	"fmt"
	"go/types"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/runtime"
)

// A managed owner can share a plain holder, never another object's
// initializer, identity mapping or value layout.
func (t nativeType) holder() bool {
	return (t.Access == runtime.OptionalHandle || t.Access == runtime.ManagedHandle) &&
		t.Embed == "" && t.Init == "" && len(t.Fields) == 0
}

// Both methods share this layout. A zero parameter denotes a service view.
// Scalar fields record their register in the XgoAttach argument window.
type managedStorage struct {
	init     string
	embedded bool
	attach   *types.Func
	fields   []storageField
}

type storageField struct {
	view  string
	param engine.Reg
}

func (s *compilation) declareAccessors(base *types.Named, spec nativeType, layouts map[string]nativeType) error {
	pos, pkg := base.Obj().Pos(), base.Obj().Pkg()
	var recv types.Type = types.NewPointer(base)
	var target nativeTarget
	opaque := types.NewVar(pos, pkg, "", types.Universe.Lookup("any").Type())
	var args []*types.Var
	switch {
	case spec.record != nil:
		target.adapter = pkg.Scope().Lookup(spec.record.Pack)
		if !spec.record.Pointer {
			recv = base
		}
	case spec.Access == runtime.OptionalHandle:
		if spec.Embed != "" {
			return fmt.Errorf("%s: native accessors require their own storage", base)
		}
		args = []*types.Var{opaque}
	case spec.Access == runtime.ManagedHandle:
		if spec.Embed != "" && !layouts[spec.Embed].holder() {
			return fmt.Errorf("%s: expected a plain embedded handle %s", base, spec.Embed)
		}
		plan := &managedStorage{init: spec.Init, embedded: spec.Embed != "", fields: make([]storageField, len(spec.Fields))}
		target.storage = plan
		if spec.Init != "" || len(spec.Fields) != 0 {
			args = []*types.Var{opaque}
		}
		fields := base.Underlying().(*types.Struct)
		for i, f := range spec.Fields {
			if layouts[f.Type].holder() {
				plan.fields[i].view = f.View
				continue
			}
			typ := fields.Field(i + 1).Type()
			if b, ok := types.Unalias(typ).(*types.Basic); !ok || b.Kind() == types.UnsafePointer || f.View != "" {
				return fmt.Errorf("%s: expected a scalar or plain handle for %s", base, f.Name)
			}
			args = append(args, types.NewVar(pos, pkg, "", typ))
			plan.fields[i].param = engine.Reg(len(args))
		}
	default:
		return fmt.Errorf("%s: invalid native handle access", base)
	}
	add := func(name string, params, results *types.Tuple) *types.Func {
		sig := types.NewSignatureType(types.NewVar(pos, pkg, "", recv), nil, nil, params, results, false)
		m := types.NewFunc(pos, pkg, name, sig)
		base.AddMethod(m)
		s.handleMethods[m] = target
		return m
	}
	add("XgoNative", nil, types.NewTuple(opaque))
	if len(args) != 0 {
		attach := add("XgoAttach", types.NewTuple(args...), nil)
		if target.storage != nil {
			target.storage.attach = attach
		}
	}
	return nil
}

// The initializer may be a script function, a direct host function or a
// reentrant adapter. Resolve it after the package has been type checked.
func (b *emitter) storageCall(m *types.Func, name string, view bool, dst engine.Reg) {
	pos := m.Pos()
	fn, ok := m.Pkg().Scope().Lookup(name).(*types.Func)
	if !ok {
		b.fail(pos, "missing native storage function %s", name)
	}
	sig := fn.Signature()
	params := sig.Params()
	arg := engine.Reg(0)
	switch {
	case view && params.Len() == 1 && isNativeHandle(params.At(0)):
		arg = 1
	case !view && params.Len() == 0:
	case !view && sig.Variadic() && params.Len() == 1:
		arg = b.literal(pos, engine.Slot{})
	default:
		b.fail(pos, "invalid arguments for native storage function %s", name)
	}
	if sig.TypeParams().Len() != 0 || sig.Results().Len() != 1 {
		b.fail(pos, "invalid native storage function %s", name)
	}
	if h, ok := b.resolveHost(fn); ok && h.Call != nil && h.Boxed == nil {
		b.boundCall(pos, dst, engine.HostCall{X: arg}, h)
	} else if id, ok := b.scriptFunction(fn); ok {
		b.emit(pos, engine.OpCall, dst, id, arg)
	} else {
		b.fail(pos, "unsupported native storage function %s", name)
	}
	if boxed := b.box(pos, sig.Results().At(0).Type(), dst); boxed != dst {
		b.move(pos, dst, boxed, engine.AnyKind)
	}
}

func (b *emitter) managedAccessor(m *types.Func, s *managedStorage) engine.Reg {
	pos := m.Pos()
	// Reuse the receiver at register zero. The result and any scalar
	// arguments can go straight into the setter's parameter window.
	var dst engine.Reg
	if m != s.attach {
		n := 1
		if s.init != "" {
			n = s.attach.Signature().Params().Len()
		}
		dst = b.reserve(pos, n)
	}
	owner := engine.Reg(0)
	if s.embedded {
		owner = b.fieldAddress(pos, 0, 1)
	}
	if m == s.attach {
		b.emit(pos, engine.OpWriteRef, owner, 1, 1)
		for i, f := range s.fields {
			index := engine.Reg(i + 2)
			if f.param != 0 {
				b.emit(pos, engine.OpWriteRef, 0, index, f.param)
				continue
			}
			value := engine.Reg(1)
			if f.view != "" {
				value = b.alloc(pos)
				b.storageCall(m, f.view, true, value)
			}
			b.emit(pos, engine.OpWriteRef, b.fieldAddress(pos, 0, index), 1, value)
		}
		return 0
	}
	b.emit(pos, engine.OpReadRef, dst, owner, 1)
	if s.init != "" {
		empty := b.alloc(pos)
		b.emit(pos, engine.OpNilRef, empty, dst, 0)
		bound := b.branchFalse(pos, empty)
		b.storageCall(m, s.init, false, dst)
		// The initializer can change the scalar arguments and the setter
		// can change the owner. Preserve the order of both reads.
		for i, f := range s.fields {
			if f.param != 0 {
				b.emit(pos, engine.OpReadRef, f.param, 0, engine.Reg(i+2))
			}
		}
		id, _ := b.scriptFunction(s.attach)
		b.emit(pos, engine.OpCall, 0, id, 0)
		b.emit(pos, engine.OpReadRef, dst, owner, 1)
		b.patch(bound)
	}
	return dst
}
