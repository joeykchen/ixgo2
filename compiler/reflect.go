package compiler

import (
	"go/token"
	"go/types"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/reflectx"
	"github.com/joeykchen/ixgo2/internal/typecheck"
	"github.com/joeykchen/ixgo2/internal/typekey"
)

// Only materialize the descriptors and wrappers used by this program.
// An earlier package may supply values to a later caller whose selections
// have not yet been checked, so keep the full set until reaching the root.
type reflectionUses struct {
	requested reflectFeatures
	pending   []reflectAdapter
	reflectFeatures
}

type reflectFeatures struct {
	signature, call, makeFunc, address, methods, field, slice, composite bool
}

// An interface call may target a promoted reflect method even when the
// wrapper supplies other methods. Compare only the selected signature.
func reflectOperation(fn *types.Func) bool {
	if fn.Pkg() != nil && fn.Pkg().Path() == "reflect" {
		return true
	}
	sig := fn.Signature()
	if recv := sig.Recv(); recv == nil || !types.IsInterface(recv.Type()) {
		return false
	}
	for _, owner := range []*types.Named{reflectedType, reflectAPI.value} {
		m, _, _ := types.LookupFieldOrMethod(owner, true, nil, fn.Name())
		method, ok := m.(*types.Func)
		if !ok {
			continue
		}
		want := method.Signature()
		if sig.Variadic() == want.Variadic() &&
			reflectTuple(sig.Params(), want.Params()) && reflectTuple(sig.Results(), want.Results()) {
			return true
		}
	}
	return false
}

// A generic body is inspected before specialization. For example Call([]T)
// can become Call([]reflect.Value). Keep unresolved parameters eligible.
func reflectTuple(got, want *types.Tuple) bool {
	if got.Len() != want.Len() {
		return false
	}
	for i := range got.Len() {
		if !reflectArgument(got.At(i).Type(), want.At(i).Type()) {
			return false
		}
	}
	return true
}

func reflectArgument(got, want types.Type) bool {
	switch t := types.Unalias(got).(type) {
	case *types.TypeParam:
		return true
	case *types.Slice:
		w, ok := want.(*types.Slice)
		return ok && reflectArgument(t.Elem(), w.Elem())
	case *types.Pointer:
		w, ok := want.(*types.Pointer)
		return ok && reflectArgument(t.Elem(), w.Elem())
	}
	return types.Identical(got, want)
}

func (u *reflectionUses) inspect(info *types.Info, root bool) {
	for _, obj := range info.Uses {
		fn, ok := obj.(*types.Func)
		if !ok {
			continue
		}
		feature := u.requested
		switch fn.Name() {
		case "NumIn", "In", "NumOut", "Out", "IsVariadic":
			feature.signature = true
		case "Set", "SetIterKey", "SetIterValue", "SetMapIndex", "Append", "Send", "TrySend", "Select":
			// Assignment can compare a named function with its unnamed counterpart.
			feature.signature = true
		case "Call", "CallSlice":
			feature.call = true
		case "MakeFunc":
			feature.makeFunc = true
		case "MapOf", "ArrayOf", "StructOf":
			feature.composite = true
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
			feature.signature, feature.address, feature.field = true, true, true
		case "DeepEqual":
			feature.address, feature.field = true, true
		case "Field", "FieldByName", "FieldByIndex", "Comparable", "Equal", "IsZero", "Implements":
			feature.field = true
		}
		// Only resolve interface signatures that could add a feature.
		if feature != u.requested && reflectOperation(fn) {
			u.requested = feature
		}
	}
	u.reflectFeatures = u.requested
	if !root {
		u.reflectFeatures = reflectFeatures{call: true, makeFunc: true, address: true, methods: true, field: true, slice: true, composite: true}
	}
	// Call arguments and MakeFunc results also require assignability checks.
	u.signature = u.signature || u.call || u.makeFunc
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
			out[i].PkgPath = typekey.Path(f.Pkg())
		}
	}
	return out
}

func (c *compiler) reflectMethod(pos token.Pos, sel *types.Selection, id engine.Reg) engine.ReflectedMethod {
	m := sel.Obj().(*types.Func)
	sig := m.Signature()
	_, child := c.methodFrame(pos, m.Name(), sig, nil)
	if c.qualifyNames {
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

type reflectAdapter struct {
	pos token.Pos
	sig *types.Signature
	typ *engine.DynamicType
}

func (c *compiler) reflectSignature(pos token.Pos, sig *types.Signature, d *engine.DynamicType) {
	if !c.reflection.signature {
		return
	}
	tuple := func(ts *types.Tuple) []*engine.DynamicType {
		out := make([]*engine.DynamicType, ts.Len())
		for i := range out {
			out[i] = c.descriptor(pos, types.Unalias(ts.At(i).Type()))
		}
		return out
	}
	s := &engine.ReflectSignature{In: tuple(sig.Params()), Out: tuple(sig.Results())}
	if sig.Variadic() {
		tail := sig.Params().At(len(s.In) - 1).Type().Underlying().(*types.Slice)
		s.Variadic = c.descriptor(pos, types.Unalias(tail.Elem()))
	}
	d.Signature = s
	if c.reflection.call || c.reflection.makeFunc {
		c.reflection.pending = append(c.reflection.pending, reflectAdapter{pos, sig, d})
	}
}

// A dependency may box a function before the caller has been checked.
// Emit only adapters requested by the complete set of packages.
func (c *compiler) reflectAdapters() {
	for _, a := range c.reflection.pending {
		d := a.typ
		if !c.reflection.signature {
			d.Signature = nil
			continue
		}
		s := d.Signature
		if c.reflection.call {
			c.reflectInvoker(a.pos, s)
		}
		if c.reflection.makeFunc {
			c.reflectFactory(a.pos, a.sig, s)
		}
	}
}

func (c *compiler) reflectInvoker(pos token.Pos, s *engine.ReflectSignature) {
	b := c.newEmitter(c.addFunction("<reflect.Call>", pos))
	b.f.Params = []engine.Kind{engine.ReflectValueKind, engine.ReferenceSlice}
	b.f.Results = []engine.Kind{engine.ReferenceSlice}
	b.reserve(pos, 2)
	args := b.reserve(pos, len(s.In))
	results := b.reserve(pos, len(s.Out))
	b.emit(pos, engine.OpBuiltin, 1, 0, 0)
	b.emit(pos, engine.OpIndirect, results, 1, args)
	b.emit(pos, engine.OpBuiltin, 0, 1, 0)
	b.finish(pos)
	s.BindInvoker(b.f)
}

// The callback receives a []reflect.Value containing one item per formal
// parameter, including the whole final slice of a variadic signature.
func (c *compiler) reflectFactory(pos token.Pos, sig *types.Signature, s *engine.ReflectSignature) {
	_, b := c.methodFrame(pos, "reflect.makeFunc", sig, nil)
	b.f.MethodWrap = true
	b.f.SignatureID = c.typeID(sig)
	cell, fn, args := b.alloc(pos), b.alloc(pos), b.alloc(pos)
	b.f.Captures = []engine.Capture{{Dst: cell}}
	result := b.reserve(pos, len(s.Out))
	b.emit(pos, engine.OpBuiltin, fn, 0, 0)
	b.emit(pos, engine.OpIndirect, args, fn, args)
	b.emit(pos, engine.OpBuiltin, fn, 1, 0)
	b.emit(pos, engine.OpReturn, result, 0, 0)
	b.finish(pos)
	s.BindFactory(b.f)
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
