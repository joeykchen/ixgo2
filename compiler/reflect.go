package compiler

import (
	"go/token"
	"go/types"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/reflectx"
	"github.com/joeykchen/ixgo2/internal/typecheck"
)

// Only materialize the descriptors and wrappers used by this program.
// An earlier package may supply values to a later caller whose selections
// have not yet been checked, so keep the full set until reaching the root.
type reflectionUses struct {
	requested reflectFeatures
	reflectFeatures
}

type reflectFeatures struct {
	call, makeFunc, address, methods, field, slice bool
}

func (u *reflectionUses) inspect(info *types.Info, root bool) {
	feature := &u.requested
	for _, obj := range info.Uses {
		fn, ok := obj.(*types.Func)
		if !ok {
			continue
		}
		if fn.Pkg() == nil || fn.Pkg().Path() != "reflect" {
			recv := fn.Signature().Recv()
			if recv == nil || !types.IsInterface(recv.Type()) {
				continue
			}
		}
		switch fn.Name() {
		case "Call", "CallSlice", "NumIn", "In", "NumOut", "Out", "IsVariadic":
			feature.call = true
		case "MakeFunc":
			feature.makeFunc = true
		case "Slice", "Slice3":
			feature.slice = true
		case "Elem", "New", "Addr", "Indirect":
			feature.address = true
		case "Method", "MethodByName", "NumMethod":
			// A method queried by index or a dynamic name may itself be
			// Value.Call, Value.Field or Value.Addr.
			feature.methods, feature.call, feature.slice = true, true, true
			feature.address, feature.field = true, true
		case "AssignableTo", "ConvertibleTo", "Convert", "CanConvert":
			// The call adapter also describes function inputs and results.
			feature.call, feature.address, feature.field = true, true, true
		case "DeepEqual":
			feature.address, feature.field = true, true
		case "Field", "FieldByName", "FieldByIndex", "Comparable", "Equal", "IsZero", "Implements":
			feature.field = true
		}
	}
	u.reflectFeatures = u.requested
	if !root {
		u.reflectFeatures = reflectFeatures{call: true, makeFunc: true, address: true, methods: true, field: true, slice: true}
	}
}

// Use the target Go ABI for offsets, never the internal slot layout.
func (c *compiler) reflectFields(st *types.Struct) []reflectx.Field {
	fields := make([]*types.Var, st.NumFields())
	for i := range fields {
		fields[i] = st.Field(i)
	}
	offsets := typecheck.Sizes.Offsetsof(fields)
	out := make([]reflectx.Field, len(fields))
	for i, f := range fields {
		out[i] = reflectx.Field{StructField: reflect.StructField{Name: f.Name(), Tag: reflect.StructTag(st.Tag(i)), Offset: uintptr(offsets[i]), Anonymous: f.Embedded()}, View: c.reflectView(f.Type())}
		if !f.Exported() && f.Pkg() != nil {
			out[i].PkgPath = packagePath(f.Pkg())
		}
	}
	return out
}

func (c *compiler) reflectMethod(pos token.Pos, sel *types.Selection, id engine.Reg) engine.ReflectedMethod {
	m := sel.Obj().(*types.Func)
	sig := m.Signature()
	_, child := c.methodFrame(pos, m.Name(), sig, nil)
	if c.p.Tracing {
		child.f.Qualified = methodName(sel.Recv(), m.Name()) + "-fm"
	}
	args := child.captureReceiver(pos, 0, c.kind(sel.Recv(), pos))
	child.returnCall(pos, engine.OpCall, id, args)
	child.f.SignatureID = child.typeID(sig)
	// Host lookup shares the exported method list and bound wrapper.
	// Only reflection inside a script needs types and method expressions.
	method := engine.ReflectedMethod{Name: m.Name(), Wrapper: child.f}
	if s := c.p.Symbols; s != nil && m.Pkg() != nil {
		s.Methods[child.f] = methodIdentity(m.Pkg(), sel.Recv(), sig)
	}
	if !c.reflection.methods {
		return method
	}
	params := []*types.Var{types.NewParam(pos, nil, "", sel.Recv())}
	params = slices.AppendSeq(params, sig.Params().Variables())
	expr := types.NewSignatureType(nil, nil, nil, types.NewTuple(params...), sig.Results(), sig.Variadic())
	method.Target = c.p.Funcs[id]
	method.Target.SignatureID = c.typeID(expr)
	method.Signature = c.descriptor(pos, sig)
	method.Expr = c.descriptor(pos, expr)
	return method
}

// The call and MakeFunc adapters use inverse conversions with identical
// signature checks. Targets use the regular call stack and instruction budget.
func (c *compiler) reflectAdapters(pos token.Pos, sig *types.Signature, d *engine.DynamicType) {
	if !c.reflection.call && !c.reflection.makeFunc {
		return
	}
	tuple := func(ts *types.Tuple) []*engine.DynamicType {
		out := make([]*engine.DynamicType, ts.Len())
		for i := range out {
			out[i] = c.descriptor(pos, types.Unalias(ts.At(i).Type()))
		}
		return out
	}
	p := engine.ReflectParams{Params: tuple(sig.Params())}
	if sig.Variadic() {
		tail := sig.Params().At(len(p.Params) - 1).Type().Underlying().(*types.Slice)
		p.Variadic = c.descriptor(pos, types.Unalias(tail.Elem()))
	}
	out := tuple(sig.Results())
	if c.reflection.call {
		d.Invoke = c.reflectInvoker(pos, d.ID, p, out)
	}
	if c.reflection.makeFunc {
		d.Factory = c.reflectFactory(pos, d.ID, sig, p.Params, out)
	}
}

func (c *compiler) reflectInvoker(pos token.Pos, owner int, p engine.ReflectParams, out []*engine.DynamicType) *engine.Function {
	b := c.newEmitter(c.addFunction("<reflect.Call>", pos))
	b.f.Params = []engine.Kind{engine.ReflectValueKind, engine.ReferenceSlice}
	b.f.Results = []engine.Kind{engine.ReferenceSlice}
	b.reserve(pos, 2)
	args := b.reserve(pos, len(p.Params))
	results := b.reserve(pos, len(out))
	b.planned(pos, 1, &engine.ReflectStep{Owner: owner, Action: engine.UnpackArgs, Base: args, Signature: p})
	b.emit(pos, engine.OpIndirect, results, 1, args)
	b.planned(pos, 0, &engine.ReflectStep{Action: engine.PackResults, Base: results, Signature: engine.ReflectParams{Params: out}})
	b.finish(pos)
	return b.f
}

// The callback receives a []reflect.Value containing one item per formal
// parameter, including the whole final slice of a variadic signature.
func (c *compiler) reflectFactory(pos token.Pos, owner int, sig *types.Signature, params, out []*engine.DynamicType) *engine.Function {
	_, b := c.methodFrame(pos, "reflect.makeFunc", sig, nil)
	b.f.MethodWrap = true
	b.f.SignatureID = c.typeID(sig)
	cell, fn, args := b.alloc(pos), b.alloc(pos), b.alloc(pos)
	b.f.Captures = []engine.Capture{{Dst: cell}}
	result := b.reserve(pos, len(out))
	b.planned(pos, fn, &engine.ReflectStep{Owner: owner, Action: engine.PackArgs, Cell: cell, Base: fn, Signature: engine.ReflectParams{Params: params}})
	b.emit(pos, engine.OpIndirect, args, fn, args)
	b.planned(pos, fn, &engine.ReflectStep{Action: engine.UnpackResults, Cell: cell, Base: result, Signature: engine.ReflectParams{Params: out}})
	b.emit(pos, engine.OpReturn, result, 0, 0)
	b.finish(pos)
	return b.f
}

// Intern child types while the parent is already visible. Maps and slices
// can refer to themselves and their compact storage kinds omit type names.
func (c *compiler) reflectCollection(pos token.Pos, typ types.Type, t *engine.DynamicType) {
	if k := t.Kind; !k.IsMap() && !k.IsSlice() && !k.IsArray() && !k.IsChannel() {
		return
	}
	u := typ.Underlying()
	if m, ok := u.(*types.Map); ok {
		t.MapKey = c.descriptor(pos, types.Unalias(m.Key()))
	}
	elem := u.(interface{ Elem() types.Type }).Elem()
	t.Elem = c.descriptor(pos, types.Unalias(elem))
	// Both SliceOf and slicing an array can return an unnamed slice that
	// is never mentioned explicitly in the source.
	if t.Kind.IsArray() && c.reflection.slice || t.Kind.IsSlice() && t.View.Name() != "" && c.reflection.field {
		c.descriptor(pos, types.NewSlice(elem))
	}
}
