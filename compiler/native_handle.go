package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/runtime"
)

type nativeType struct {
	runtime.NativeHandle
	record *runtime.NativeRecord
	value  *runtime.NativeValueType
}

type nativeTarget struct {
	adapter types.Object
	value   *runtime.NativeMethod
	set     *runtime.NativeMethodSet
}

// Use the same checker for storage declarations and user methods. A type
// inserted directly into the package scope cannot receive source methods.
func (s *compilation) declareHandles(checker *types.Checker, pkg *types.Package, handles map[string]nativeType) error {
	names := slices.Sorted(maps.Keys(handles))
	layouts, err := s.handleLayouts(pkg, names, handles)
	if err != nil {
		return err
	}
	if err := checker.Files([]*ast.File{layouts}); err != nil {
		return err
	}
	interfaces, err := declareInterfaces(pkg, names, handles)
	if err != nil {
		return err
	}
	if s.handleMethods == nil {
		s.handleMethods = make(map[*types.Func]nativeTarget)
	}
	for _, name := range names {
		spec := handles[name]
		base := pkg.Scope().Lookup(name).Type().(*types.Named)
		if spec.record != nil {
			s.declareAccessors(base, spec.record)
			continue
		}
		taken := make(map[string]bool)
		for field := range base.Underlying().(*types.Struct).Fields() {
			taken[field.Name()] = true
		}
		if spec.Accessors {
			if spec.Embed != "" || taken["XgoNative"] || taken["XgoAttach"] {
				return fmt.Errorf("%s: native accessors require their own storage and method names", base)
			}
			s.declareAccessors(base, nil)
			taken["XgoAttach"] = true
		}
		for name, target := range spec.methods {
			if name == "XgoNative" && target.set != nil && target.set.Interface != "" {
				// Grant the getter on this interface only. Its concrete
				// implementation is supplied by Accessors or the package.
				iface := interfaces[target.set.Interface]
				if iface.getter {
					return fmt.Errorf("%s: duplicate native interface accessor", iface.typ)
				}
				iface.getter = true
				result := types.NewVar(base.Obj().Pos(), pkg, "", types.Universe.Lookup("any").Type())
				iface.add(name, nil, types.NewTuple(result), false)
				continue
			}
			if !token.IsIdentifier(name) || !token.IsExported(name) || name == "XgoNative" {
				return fmt.Errorf("%s: invalid native method %q", base, name)
			}
			if taken[name] {
				return fmt.Errorf("%s: duplicate native method %s", base, name)
			}
			taken[name] = true
			var prefix string
			if target.set != nil {
				prefix = target.set.Prefix
			} else {
				prefix = spec.value.Prefix
			}
			target.adapter = pkg.Scope().Lookup(prefix + name)
			if target.adapter == nil {
				return fmt.Errorf("%s.%s: missing adapter %s%s", base, name, prefix, name)
			}
			m, err := s.declareNativeMethod(base, handles, interfaces, name, target)
			if err != nil {
				return fmt.Errorf("%s.%s: %w", base, name, err)
			}
			if set := target.set; set != nil && set.Interface != "" {
				sig := m.Signature()
				interfaces[set.Interface].add(name, sig.Params(), sig.Results(), sig.Variadic())
			}
		}
	}
	for _, iface := range interfaces {
		iface.typ.SetUnderlying(types.NewInterfaceType(iface.methods, nil).Complete())
	}
	return nil
}

func (s *compilation) declareAccessors(base *types.Named, record *runtime.NativeRecord) {
	pos, pkg := base.Obj().Pos(), base.Obj().Pkg()
	var recv types.Type = types.NewPointer(base)
	var adapter types.Object
	if record != nil {
		adapter = pkg.Scope().Lookup(record.Pack)
		if !record.Pointer {
			recv = base
		}
	}
	opaque := types.NewTuple(types.NewVar(pos, pkg, "", types.Universe.Lookup("any").Type()))
	add := func(name string, params, results *types.Tuple) {
		sig := types.NewSignatureType(types.NewVar(pos, pkg, "", recv), nil, nil, params, results, false)
		m := types.NewFunc(pos, pkg, name, sig)
		base.AddMethod(m)
		s.handleMethods[m] = nativeTarget{adapter: adapter}
	}
	add("XgoNative", nil, opaque)
	if record == nil {
		add("XgoAttach", opaque, nil)
	}
}

// Reserve all interface names before building signatures. Method arguments
// may refer to the same interface or to one on a later receiver.
type nativeInterface struct {
	owner   string
	typ     *types.Named
	methods []*types.Func
	getter  bool
}

func (i *nativeInterface) add(name string, params, results *types.Tuple, variadic bool) {
	obj := i.typ.Obj()
	sig := types.NewSignatureType(nil, nil, nil, params, results, variadic)
	i.methods = append(i.methods, types.NewFunc(obj.Pos(), obj.Pkg(), name, sig))
}

func declareInterfaces(pkg *types.Package, names []string, layouts map[string]nativeType) (map[string]*nativeInterface, error) {
	all := map[string]*nativeInterface{}
	for _, owner := range names {
		pos := pkg.Scope().Lookup(owner).Pos()
		for _, set := range layouts[owner].Methods {
			name := set.Interface
			if name == "" {
				continue
			}
			if !token.IsIdentifier(name) || name == "_" || len(set.Names) == 0 {
				return nil, fmt.Errorf("%s.%s: invalid native interface %q", pkg.Path(), owner, name)
			}
			iface := all[name]
			if iface == nil {
				obj := types.NewTypeName(pos, pkg, name, nil)
				iface = &nativeInterface{owner: owner, typ: types.NewNamed(obj, nil, nil)}
				if pkg.Scope().Insert(obj) != nil {
					return nil, fmt.Errorf("%s.%s: duplicate native interface %s", pkg.Path(), owner, name)
				}
				all[name] = iface
			}
			if iface.owner != owner {
				return nil, fmt.Errorf("%s.%s: duplicate native interface %s", pkg.Path(), owner, name)
			}
		}
	}
	return all, nil
}

func (t nativeType) methods(yield func(string, nativeTarget) bool) {
	if t.value != nil {
		for i := range t.value.Methods {
			m := &t.value.Methods[i]
			if !yield(m.Name, nativeTarget{value: m}) {
				return
			}
		}
		return
	}
	for i := range t.Methods {
		set := &t.Methods[i]
		for _, name := range set.Names {
			if !yield(name, nativeTarget{set: set}) {
				return
			}
		}
	}
}

func (s *compilation) declareNativeMethod(base *types.Named, layouts map[string]nativeType, interfaces map[string]*nativeInterface, name string, target nativeTarget) (*types.Func, error) {
	obj := base.Obj()
	pos, pkg := obj.Pos(), obj.Pkg()
	h := s.hosts[target.adapter]
	sig := h.signature
	if (h.Call == nil && h.Callback == nil) || h.Boxed != nil || sig == nil ||
		sig.Params().Len() == 0 || !isNativeHandle(sig.Params().At(0)) {
		return nil, fmt.Errorf("expected %s to take a native handle as its first argument", target.adapter.Name())
	}
	var recv types.Type = types.NewPointer(base)
	if value := target.value; value != nil {
		if h.Callback != nil {
			return nil, fmt.Errorf("value method cannot reenter")
		}
		if !value.Pointer {
			recv = base
		}
	}
	results, err := target.results(pkg, layouts, sig.Results())
	if err != nil {
		return nil, err
	}
	args := slices.Collect(sig.Params().Variables())[1:]
	if set := target.set; set != nil {
		for i, input := range set.Inputs {
			if i >= len(args) {
				return nil, fmt.Errorf("too many projected inputs")
			}
			if input == "" {
				continue
			}
			name, ptr := strings.CutPrefix(input, "*")
			r, iface := layouts[name].record, interfaces[input]
			var typ types.Type
			switch {
			case isNativeHandle(args[i]) && r != nil && ptr == r.Pointer:
				typ = pkg.Scope().Lookup(name).Type()
				if ptr {
					typ = types.NewPointer(typ)
				}
			case isNativeHandle(args[i]) && iface != nil && set.Unwrap != "":
				typ = iface.typ
			case iface != nil:
				if cb, ok := types.Unalias(args[i].Type()).(*types.Signature); ok {
					typ = iface.callback(cb)
				}
			}
			if typ == nil {
				return nil, fmt.Errorf("cannot project input %d as %s", i+1, input)
			}
			args[i] = types.NewVar(pos, pkg, "", typ)
		}
	}
	msig := types.NewSignatureType(types.NewVar(pos, pkg, "", recv), nil, nil, types.NewTuple(args...), results, sig.Variadic())
	m := types.NewFunc(pos, pkg, name, msig)
	base.AddMethod(m)
	s.handleMethods[m] = target
	return m, nil
}

// Host callbacks carry script objects back into the VM. Project only their
// top-level any parameters, retaining the scalar arguments and results.
func (i *nativeInterface) callback(sig *types.Signature) types.Type {
	args := slices.Collect(sig.Params().Variables())
	changed := false
	for j, v := range args {
		if isNativeHandle(v) {
			args[j] = types.NewVar(v.Pos(), v.Pkg(), v.Name(), i.typ)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return types.NewSignatureType(nil, nil, nil, types.NewTuple(args...), sig.Results(), sig.Variadic())
}

func isNativeHandle(v *types.Var) bool {
	return types.Identical(v.Type(), types.Universe.Lookup("any").Type())
}

// Only layout names enter the syntax tree. Give each one a distinct valid
// position so type errors and debugger locations stay inside the file.
func (s *compilation) handleLayouts(pkg *types.Package, names []string, handles map[string]nativeType) (*ast.File, error) {
	files := s.p.Files
	start := token.Pos(files.Base())
	pos := start
	ident := func(name string) *ast.Ident {
		id := &ast.Ident{NamePos: pos, Name: name}
		pos = id.End() + 1
		return id
	}
	file := &ast.File{Package: start, Name: ident(pkg.Name()), FileStart: start}
	var lines []int
	for _, name := range names {
		lines = append(lines, int(pos-start))
		spec := handles[name]
		t := &ast.TypeSpec{Name: ident(name)}
		fields := &ast.FieldList{Opening: pos}
		t.Type = &ast.StructType{Struct: pos, Fields: fields}
		add := func(name, typ string) {
			fields.List = append(fields.List, &ast.Field{Names: []*ast.Ident{ident(name)}, Type: ident(typ)})
		}
		if r := spec.record; r != nil {
			h := s.hosts[pkg.Scope().Lookup(r.Pack)]
			sig := h.signature
			if h.Call == nil || h.Callback != nil || h.Boxed != nil || sig == nil || sig.Variadic() || sig.Params().Len() != len(r.Fields) ||
				sig.Results().Len() != 1 || !isNativeHandle(sig.Results().At(0)) {
				return nil, fmt.Errorf("%s.%s: invalid record adapter %q", pkg.Path(), name, r.Pack)
			}
			for i, field := range r.Fields {
				typ, ok := types.Unalias(sig.Params().At(i).Type()).(*types.Basic)
				if !token.IsIdentifier(field) || !token.IsExported(field) || field == "XgoNative" || !ok || typ.Kind() == types.UnsafePointer {
					return nil, fmt.Errorf("%s.%s: invalid record field %q", pkg.Path(), name, field)
				}
				add(field, typ.Name())
			}
		} else if spec.Embed == "" {
			add("native", "any")
		} else {
			if embedded, ok := handles[spec.Embed]; !ok || embedded.record != nil {
				return nil, fmt.Errorf("%s.%s: missing embedded handle %s", pkg.Path(), name, spec.Embed)
			}
			fields.List = append(fields.List, &ast.Field{Type: ident(spec.Embed)})
		}
		for _, f := range spec.Fields {
			if !token.IsIdentifier(f.Name) || f.Name == "_" || !token.IsIdentifier(f.Type) {
				return nil, fmt.Errorf("%s.%s: invalid native field %q %q", pkg.Path(), name, f.Name, f.Type)
			}
			add(f.Name, f.Type)
		}
		fields.Closing = pos
		pos++
		file.Decls = append(file.Decls, &ast.GenDecl{Tok: token.TYPE, TokPos: t.Pos(), Specs: []ast.Spec{t}})
	}
	file.FileEnd = pos
	f := files.AddFile(pkg.Path()+"/<native>", int(start), int(pos-start))
	for _, offset := range lines {
		f.AddLine(offset)
	}
	return file, nil
}

// Materialize only reachable methods. Keeping a named entry preserves
// debugger hooks, scoped exits, deferred calls and interface dispatch.
func (c *compiler) handleFrame(m *types.Func, target nativeTarget) engine.Reg {
	pos, sig := m.Pos(), m.Signature()
	recv := sig.Recv().Type()
	id := c.declaredFunction(m, pos)
	c.funcs[m] = id
	b := c.newEmitter(id)
	b.addParam(pos, recv)
	b.wrapperSignature(pos, sig)
	if target.set == nil && target.value == nil {
		b.handleAccessor(m, target.adapter)
		return id
	}
	// Public results and optional writeback occupy a single host window.
	// Only a packed result needs a separate script record.
	width := len(b.f.Results)
	if target.value != nil && target.value.Writeback {
		width++
	}
	result := b.reserve(pos, width)
	dst := result
	if target.resultType() != "" {
		dst = b.alloc(pos)
		b.zero(pos, dst, sig.Results().At(0).Type())
	}
	if target.value != nil {
		b.valueBody(m, target, result)
	} else {
		b.handleBody(m, target, result)
	}
	if dst != result {
		b.emit(pos, engine.OpInitField, dst, 0, result)
	}
	b.f.BodyEnd = b.pc()
	b.finishWithResult(pos, dst)
	return id
}

func (b *emitter) nativeAccessor(m *types.Func, recv types.Type) engine.Reg {
	pos := m.Pos()
	access, index, _ := types.LookupFieldOrMethod(recv, false, m.Pkg(), "XgoNative")
	fn, ok := access.(*types.Func)
	if !ok || len(index) != 1 || !types.Identical(fn.Signature().Recv().Type(), recv) ||
		fn.Signature().Params().Len() != 0 || fn.Signature().Results().Len() != 1 || !isNativeHandle(fn.Signature().Results().At(0)) {
		b.fail(pos, "native receiver %v requires XgoNative() any", recv)
	}
	get, ok := b.scriptFunction(fn)
	if !ok {
		b.fail(pos, "missing native accessor for %v", recv)
	}
	return get
}

func (b *emitter) handleBody(m *types.Func, target nativeTarget, dst engine.Reg) {
	pos, sig, set := m.Pos(), m.Signature(), target.set
	// Resolve lazy storage after all arguments have been evaluated.
	b.emit(pos, engine.OpCall, 0, b.nativeAccessor(m, sig.Recv().Type()), 0)
	project := set.Unwrap != "" || len(set.Inputs) != 0
	if project {
		b.nativeArgs(m, set.Unwrap, set.Inputs, 0, len(b.f.Params))
	}
	if h, direct := b.resolveHost(target.adapter); direct {
		plan := engine.HostCall{Method: !project && set.Result == ""}
		if sig.Params().Len() == 1 {
			plan.Y = 1
		}
		b.boundCall(pos, dst, plan, h)
	} else {
		// Callback and suspendable adapters use a reentrant frame.
		b.emit(pos, engine.OpCall, dst, b.funcs[target.adapter], 0)
	}
}

// Match the ordinary pointer getter so the same host method plan can
// read an attached handle, with the nil path available for stepping.
func (b *emitter) handleAccessor(m *types.Func, adapter types.Object) {
	pos := m.Pos()
	if m.Name() == "XgoAttach" {
		b.emit(pos, engine.OpWriteRef, 0, 1, 1)
		b.f.BodyEnd = b.pc()
		b.finish(pos)
		return
	}
	dst := b.alloc(pos)
	_, ptr := m.Signature().Recv().Type().(*types.Pointer)
	if ptr {
		zero := b.literal(pos, engine.Slot{})
		b.emit(pos, engine.OpPointerEqual, dst, 0, zero)
		read := b.branchFalse(pos, dst)
		b.returnRegister(pos, zero)
		b.patch(read)
	}
	if adapter == nil {
		b.emit(pos, engine.OpReadRef, dst, 0, 1)
	} else {
		h := b.hosts[adapter]
		n := h.signature.Params().Len()
		args := b.reserve(pos, n)
		op, first := engine.OpGetField, engine.Reg(0)
		if ptr {
			op, first = engine.OpReadRef, 1
		}
		for i := range n {
			b.emit(pos, op, args+engine.Reg(i), 0, first+engine.Reg(i))
		}
		plan := engine.HostCall{X: args}
		if n == 2 {
			plan.Y = args + 1
		}
		b.boundCall(pos, dst, plan, h)
	}
	b.returnRegister(pos, dst)
	b.f.BodyEnd = b.pc()
	b.finish(pos)
}
