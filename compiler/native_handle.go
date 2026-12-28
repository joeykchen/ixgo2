package compiler

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/runtime"
)

type nativeType struct {
	runtime.NativeHandle
	value *runtime.NativeValueType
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
	layouts, err := handleLayouts(s.p.Files, pkg, names, handles)
	if err != nil {
		return err
	}
	if err := checker.Files([]*ast.File{layouts}); err != nil {
		return err
	}
	if s.handleMethods == nil {
		s.handleMethods = make(map[*types.Func]nativeTarget)
	}
	for _, name := range names {
		spec := handles[name]
		base := pkg.Scope().Lookup(name).Type().(*types.Named)
		taken := make(map[string]bool)
		for field := range base.Underlying().(*types.Struct).Fields() {
			taken[field.Name()] = true
		}
		if spec.Accessors {
			if spec.Embed != "" || taken["XgoNative"] || taken["XgoAttach"] {
				return fmt.Errorf("%s: native accessors require their own storage and method names", base)
			}
			s.declareAccessors(base)
			taken["XgoAttach"] = true
		}
		interfaces := make(map[string][]*types.Func)
		for name, target := range spec.methods {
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
			m, err := s.declareNativeMethod(base, handles, name, target)
			if err != nil {
				return fmt.Errorf("%s.%s: %w", base, name, err)
			}
			if set := target.set; set != nil && set.Interface != "" {
				sig := m.Signature()
				method := types.NewSignatureType(nil, nil, nil, sig.Params(), sig.Results(), sig.Variadic())
				interfaces[set.Interface] = append(interfaces[set.Interface], types.NewFunc(m.Pos(), pkg, name, method))
			}
		}
		if err := declareInterfaces(base, interfaces); err != nil {
			return err
		}
	}
	return nil
}

func (s *compilation) declareAccessors(base *types.Named) {
	pos, pkg := base.Obj().Pos(), base.Obj().Pkg()
	opaque := types.Universe.Lookup("any").Type()
	add := func(name string, params, results *types.Tuple) {
		recv := types.NewVar(pos, pkg, "", types.NewPointer(base))
		m := types.NewFunc(pos, pkg, name, types.NewSignatureType(recv, nil, nil, params, results, false))
		base.AddMethod(m)
		s.handleMethods[m] = nativeTarget{}
	}
	add("XgoNative", nil, types.NewTuple(types.NewVar(pos, pkg, "", opaque)))
	add("XgoAttach", types.NewTuple(types.NewVar(pos, pkg, "", opaque)), nil)
}

// Build a separate interface for each explicit grant. The source can
// extend it with callbacks and other methods that require custom bodies.
func declareInterfaces(base *types.Named, interfaces map[string][]*types.Func) error {
	pkg := base.Obj().Pkg()
	for _, name := range slices.Sorted(maps.Keys(interfaces)) {
		if !token.IsIdentifier(name) || name == "_" {
			return fmt.Errorf("%s: invalid native interface %q", base, name)
		}
		iface := types.NewInterfaceType(interfaces[name], nil).Complete()
		obj := types.NewTypeName(base.Obj().Pos(), pkg, name, nil)
		types.NewNamed(obj, iface, nil)
		if pkg.Scope().Insert(obj) != nil {
			return fmt.Errorf("%s: duplicate native interface %s", base, name)
		}
	}
	return nil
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

func (s *compilation) declareNativeMethod(base *types.Named, layouts map[string]nativeType, name string, target nativeTarget) (*types.Func, error) {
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
	msig := types.NewSignatureType(types.NewVar(pos, pkg, "", recv), nil, nil, types.NewTuple(args...), results, sig.Variadic())
	m := types.NewFunc(pos, pkg, name, msig)
	base.AddMethod(m)
	s.handleMethods[m] = target
	return m, nil
}

func isNativeHandle(v *types.Var) bool {
	return types.Identical(v.Type(), types.Universe.Lookup("any").Type())
}

// Only layout names enter the syntax tree. Give each one a distinct valid
// position so type errors and debugger locations stay inside the file.
func handleLayouts(files *token.FileSet, pkg *types.Package, names []string, handles map[string]nativeType) (*ast.File, error) {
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
		if spec.Embed == "" {
			fields.List = append(fields.List, &ast.Field{Names: []*ast.Ident{ident("native")}, Type: ident("any")})
		} else {
			if _, ok := handles[spec.Embed]; !ok {
				return nil, fmt.Errorf("%s.%s: missing embedded handle %s", pkg.Path(), name, spec.Embed)
			}
			fields.List = append(fields.List, &ast.Field{Type: ident(spec.Embed)})
		}
		for _, f := range spec.Fields {
			if !token.IsIdentifier(f.Name) || f.Name == "_" || !token.IsIdentifier(f.Type) {
				return nil, fmt.Errorf("%s.%s: invalid native field %q %q", pkg.Path(), name, f.Name, f.Type)
			}
			fields.List = append(fields.List, &ast.Field{Names: []*ast.Ident{ident(f.Name)}, Type: ident(f.Type)})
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
	if target.adapter == nil {
		b.handleAccessor(m)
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

func (b *emitter) handleBody(m *types.Func, target nativeTarget, dst engine.Reg) {
	pos, sig := m.Pos(), m.Signature()
	recv := sig.Recv().Type()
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
	// Resolve lazy storage after all arguments have been evaluated.
	b.emit(pos, engine.OpCall, 0, get, 0)
	if target.set.Unwrap != "" {
		b.nativeArgs(m, target.set.Unwrap, 0, len(b.f.Params))
	}
	if h, direct := b.resolveHost(target.adapter); direct {
		plan := engine.HostCall{Method: target.set.Unwrap == "" && target.set.Result == ""}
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
func (b *emitter) handleAccessor(m *types.Func) {
	pos := m.Pos()
	if m.Name() == "XgoNative" {
		zero, dst := b.literal(pos, engine.Slot{}), b.alloc(pos)
		b.emit(pos, engine.OpPointerEqual, dst, 0, zero)
		read := b.branchFalse(pos, dst)
		b.returnRegister(pos, zero)
		b.patch(read)
		b.emit(pos, engine.OpReadRef, dst, 0, 1)
		b.returnRegister(pos, dst)
	} else {
		b.emit(pos, engine.OpWriteRef, 0, 1, 1)
	}
	b.f.BodyEnd = b.pc()
	b.finish(pos)
}
