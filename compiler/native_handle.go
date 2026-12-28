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
		for name, value := range spec.methods {
			if !token.IsIdentifier(name) || !token.IsExported(name) || name == "XgoNative" {
				return fmt.Errorf("%s: invalid native method %q", base, name)
			}
			if taken[name] {
				return fmt.Errorf("%s: duplicate native method %s", base, name)
			}
			taken[name] = true
			prefix := spec.Prefix
			if value != nil {
				prefix = spec.value.Prefix
			}
			if err := s.declareNativeMethod(base, handles, prefix, name, value); err != nil {
				return fmt.Errorf("%s.%s: %w", base, name, err)
			}
		}
	}
	return nil
}

func (t nativeType) methods(yield func(string, *runtime.NativeMethod) bool) {
	for _, name := range t.Methods {
		if !yield(name, nil) {
			return
		}
	}
	if t.value != nil {
		for i := range t.value.Methods {
			m := &t.value.Methods[i]
			if !yield(m.Name, m) {
				return
			}
		}
	}
}

func (s *compilation) declareNativeMethod(base *types.Named, layouts map[string]nativeType, prefix, name string, value *runtime.NativeMethod) error {
	obj := base.Obj()
	pos, pkg := obj.Pos(), obj.Pkg()
	target := pkg.Scope().Lookup(prefix + name)
	h := s.hosts[target]
	sig := h.signature
	if (h.Call == nil && h.Callback == nil) || h.Boxed != nil || sig == nil ||
		sig.Params().Len() == 0 || !isNativeHandle(sig.Params().At(0)) {
		return fmt.Errorf("expected %s%s to take a native handle as its first argument", prefix, name)
	}
	var recv types.Type = types.NewPointer(base)
	results := sig.Results()
	if value != nil {
		if h.Callback != nil {
			return fmt.Errorf("value method cannot reenter")
		}
		if !value.Pointer {
			recv = base
		}
		var err error
		results, err = valueResults(pkg, layouts, value, results)
		if err != nil {
			return err
		}
	}
	args := slices.Collect(sig.Params().Variables())[1:]
	msig := types.NewSignatureType(types.NewVar(pos, pkg, "", recv), nil, nil, types.NewTuple(args...), results, sig.Variadic())
	m := types.NewFunc(pos, pkg, name, msig)
	base.AddMethod(m)
	s.handleMethods[m] = nativeTarget{target, value}
	return nil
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
	if target.value != nil {
		b.valueBody(m, target)
		return id
	}
	dst := b.reserve(pos, len(b.f.Results))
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
	if h, direct := b.resolveHost(target.adapter); direct {
		plan := engine.HostCall{Method: true}
		if sig.Params().Len() == 1 {
			plan.Y = 1
		}
		b.boundCall(pos, dst, plan, h)
	} else {
		// Callback and suspendable adapters use a reentrant frame.
		b.emit(pos, engine.OpCall, dst, b.funcs[target.adapter], 0)
	}
	b.f.BodyEnd = b.pc()
	b.finishWithResult(pos, dst)
	return id
}
