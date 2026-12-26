package main

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strconv"
)

// Discover opaque values in the framework, not in its dependencies. A public
// field belongs to the ordinary record API and must not disappear into a handle.
func (c *classExport) inferValues(pkg *types.Package, g *packageBindings, exports exportFiles, shared *scriptPackage) {
	// The existing alias emitter handles other names for the same type.
	seen := make(map[*types.Named]bool)
	var boxes []string
	for _, name := range packageNames[*types.TypeName](pkg)() {
		if name == c.root || name == c.base || slices.Contains(g.Exclude, "New"+name) ||
			shared != nil && (shared.hasType(name) || shared.decls["New"+name] == token.FUNC) {
			continue
		}
		ctor, _ := pkg.Scope().Lookup("New" + name).(*types.Func)
		t, ok := types.Unalias(pkg.Scope().Lookup(name).Type()).(*types.Named)
		if !ok || seen[t] || t.TypeParams().Len() != 0 || !valueConstructor(ctor, t) || !opaqueStruct(t) {
			continue
		}
		// Prefer the definition over a local alias with its own constructor.
		if def := t.Obj(); def.Pkg() == pkg && def.Name() != name && def.Exported() {
			continue
		}
		set := types.NewMethodSet(types.NewPointer(t))
		obj := g.Objects[name] // keep forward directives
		obj.Clone = copyMethod(t, set)
		if obj.Clone == "" && !payloadType(t, set, ctor) {
			continue
		}
		seen[t] = true
		decls := exports.valueDecls(t.Obj().Pkg().Path())
		if obj.Clone == "" && decls.transparent(t) && exports.valueDecls(pkg.Path())[ctor.Name()].constructs(t, ctor) {
			boxes = append(boxes, name)
		}
		obj.Value = true
		obj.Mutating = decls.writebacks(t, set)
		if g.Objects == nil {
			g.Objects = make(map[string]objectBinding)
		}
		g.Objects[name] = obj
	}
	// A framework has just one implicit conversion for any arguments.
	// Ambiguous wrappers keep their native constructor and methods.
	if len(boxes) == 1 {
		name := boxes[0]
		obj := g.Objects[name]
		obj.Payload = "Raw"
		g.Objects[name] = obj
	}
}

func opaqueStruct(t *types.Named) bool {
	st, ok := t.Underlying().(*types.Struct)
	if !ok || st.NumFields() == 0 {
		return false
	}
	for f := range st.Fields() {
		if f.Exported() || f.Embedded() {
			return false
		}
	}
	return true
}

func copyMethod(t *types.Named, set *types.MethodSet) string {
	var name string
	for _, method := range []string{"InitFrom", "CloneFrom", "CopyFrom"} {
		if sel := set.Lookup(nil, method); sel != nil && cloneMethod(sel.Obj().(*types.Func), t) {
			if name != "" {
				return ""
			}
			name = method
		}
	}
	return name
}

func payloadType(t *types.Named, set *types.MethodSet, ctor *types.Func) bool {
	st := t.Underlying().(*types.Struct)
	raw, setter := set.Lookup(nil, "Raw"), set.Lookup(nil, "Set")
	return st.NumFields() == 1 && types.Identical(st.Field(0).Type(), types.Universe.Lookup("any").Type()) &&
		payloadConstructor(ctor, t) && raw != nil && payloadGetter(raw.Obj().(*types.Func), t) &&
		setter != nil && payloadSetter(setter.Obj().(*types.Func), t)
}

type valueDecls map[string]valueDecl

type valueDecl struct {
	*ast.FuncDecl
	imports []*ast.ImportSpec
}

// Read the same target files as go list, once per defining package. Missing
// source disables unboxing and forces pointer methods to write back.
func (exports exportFiles) valueDecls(path string) valueDecls {
	if d, ok := exports.decls[path]; ok {
		return d
	}
	d := make(valueDecls)
	for _, name := range exports.GoFiles[path] {
		src, err := exports.Source(path, name, "")
		if err != nil {
			continue
		}
		for _, decl := range src.Tree.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
				key := fn.Name.Name
				if fn.Recv != nil {
					key = receiverName(fn.Recv) + "." + key
				}
				d[key] = valueDecl{fn, src.Tree.Imports}
			}
		}
	}
	exports.decls[path] = d
	return d
}

func singleReturn(stmts []ast.Stmt) ast.Expr {
	if len(stmts) == 1 {
		if r, ok := stmts[0].(*ast.ReturnStmt); ok && len(r.Results) == 1 {
			return r.Results[0]
		}
	}
	return nil
}

func isIdent(expr ast.Expr, name string) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == name && name != "_"
}

func param(fields *ast.FieldList) string {
	if fields.NumFields() == 1 && len(fields.List[0].Names) == 1 {
		return fields.List[0].Names[0].Name
	}
	return ""
}

// An alias may forward the constructor unchanged to its defining package.
func (fn valueDecl) constructs(t *types.Named, ctor *types.Func) bool {
	if ctor.Pkg() == t.Obj().Pkg() && ctor.Name() == "New"+t.Obj().Name() {
		return true
	}
	if fn.FuncDecl == nil {
		return false
	}
	call, ok := singleReturn(fn.Body.List).(*ast.CallExpr)
	if !ok || len(call.Args) != 1 || !isIdent(call.Args[0], param(fn.Type.Params)) {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "New"+t.Obj().Name() {
		return false
	}
	for _, imp := range fn.imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if path == t.Obj().Pkg().Path() {
			alias := t.Obj().Pkg().Name()
			if imp.Name != nil {
				alias = imp.Name.Name
			}
			return isIdent(sel.X, alias)
		}
	}
	return false
}

// The optimized representation bypasses both NewT and Set. Recognize just
// the identity-preserving constructor, direct getter and nil-safe replacement.
// A matching signature alone can't rule out validation or side effects.
func (d valueDecls) transparent(t *types.Named) bool {
	name := t.Obj().Name()
	get := d[name+".Raw"].FuncDecl
	if get == nil {
		return false
	}
	raw, ok := singleReturn(get.Body.List).(*ast.SelectorExpr)
	return ok && isIdent(raw.X, param(get.Recv)) && raw.Sel.Name == t.Underlying().(*types.Struct).Field(0).Name() &&
		d["New"+name].unboxes(name) && d[name+".Set"].replaces(name)
}

// Return an existing T unchanged and wrap every other argument exactly once.
func (fn valueDecl) unboxes(name string) bool {
	if fn.FuncDecl == nil || len(fn.Body.List) != 2 {
		return false
	}
	arg := param(fn.Type.Params)
	check, ok := fn.Body.List[0].(*ast.IfStmt)
	if !ok || check.Else != nil {
		return false
	}
	init, ok := check.Init.(*ast.AssignStmt)
	if !ok || init.Tok != token.DEFINE || len(init.Lhs) != 2 || len(init.Rhs) != 1 {
		return false
	}
	// The left side of a short declaration contains only identifiers.
	test, ok := init.Rhs[0].(*ast.TypeAssertExpr)
	if !ok || !isIdent(test.X, arg) || !isIdent(test.Type, name) ||
		!isIdent(check.Cond, init.Lhs[1].(*ast.Ident).Name) ||
		!isIdent(singleReturn(check.Body.List), init.Lhs[0].(*ast.Ident).Name) {
		return false
	}
	lit, ok := singleReturn(fn.Body.List[1:]).(*ast.CompositeLit)
	if !ok || !isIdent(lit.Type, name) || len(lit.Elts) != 1 {
		return false
	}
	value := lit.Elts[0]
	if kv, ok := value.(*ast.KeyValueExpr); ok {
		value = kv.Value
	}
	return isIdent(value, arg)
}

// Accept only a nil-guarded replacement of the receiver by NewT(v).
func (fn valueDecl) replaces(name string) bool {
	if fn.FuncDecl == nil || len(fn.Body.List) != 1 {
		return false
	}
	guard, ok := fn.Body.List[0].(*ast.IfStmt)
	if !ok || guard.Init != nil || guard.Else != nil || len(guard.Body.List) != 1 {
		return false
	}
	recv, arg := param(fn.Recv), param(fn.Type.Params)
	cond, ok := guard.Cond.(*ast.BinaryExpr)
	if !ok || cond.Op != token.NEQ || !isIdent(cond.X, recv) || !isIdent(cond.Y, "nil") || arg == "nil" || recv == "nil" {
		return false
	}
	assign, ok := guard.Body.List[0].(*ast.AssignStmt)
	if !ok || assign.Tok != token.ASSIGN || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
		return false
	}
	dst, ok := assign.Lhs[0].(*ast.StarExpr)
	call, direct := assign.Rhs[0].(*ast.CallExpr)
	return ok && isIdent(dst.X, recv) && direct && isIdent(call.Fun, "New"+name) &&
		len(call.Args) == 1 && isIdent(call.Args[0], arg)
}

func (d valueDecls) writebacks(t *types.Named, set *types.MethodSet) []string {
	prefix := t.Obj().Name() + "."
	reads := make(map[string]bool)
	var readOnly func(string) bool
	readOnly = func(name string) bool {
		if read, ok := reads[name]; ok {
			return read
		}
		reads[name] = false // cycles require writeback
		reads[name] = readsReceiver(t, d[prefix+name].FuncDecl, readOnly)
		return reads[name]
	}
	var names []string
	for sel := range set.Methods() {
		fn := sel.Obj().(*types.Func)
		if _, ptr := types.Unalias(fn.Signature().Recv().Type()).(*types.Pointer); ptr && fn.Exported() && !readOnly(fn.Name()) {
			names = append(names, fn.Name())
		}
	}
	return names
}

// Omit the copy only if every use preserves the receiver's own storage.
// Assigning a slice element, for example, changes the shared backing array.
// Taking a field address, passing the receiver or calling unknown code may
// change the struct itself.
func readsReceiver(t *types.Named, fn *ast.FuncDecl, readOnly func(string) bool) bool {
	if fn == nil {
		return false
	}
	recv := param(fn.Recv)
	if recv == "" || recv == "_" {
		return true
	}
	read := true
	ast.PreorderStack(fn.Body, nil, func(node ast.Node, stack []ast.Node) bool {
		if id, ok := node.(*ast.Ident); ok && read && id.Name == recv {
			read = len(stack) >= 2 && receiverRead(t, id, stack, readOnly)
		}
		return read
	})
	return read
}

func receiverRead(t *types.Named, id *ast.Ident, stack []ast.Node, readOnly func(string) bool) bool {
	expr, use := stack[len(stack)-1], stack[len(stack)-2]
	// A by-value argument such as print(*p) cannot replace *p.
	if _, ok := expr.(*ast.StarExpr); ok {
		call, ok := use.(*ast.CallExpr)
		return ok && call.Fun != expr
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.X != id {
		return false
	}
	if call, ok := use.(*ast.CallExpr); ok && call.Fun == sel {
		return readOnly(sel.Sel.Name)
	}
	field, _, _ := types.LookupFieldOrMethod(t, true, t.Obj().Pkg(), sel.Sel.Name)
	if _, ok := field.(*types.Var); !ok {
		return false
	}
	switch use.(type) {
	case *ast.IndexExpr, *ast.SliceExpr:
		switch field.Type().Underlying().(type) {
		case *types.Slice, *types.Map:
			return true
		}
	}
	return fieldRead(sel, stack[:len(stack)-1])
}

// An array element can still address part of the receiver. Follow indexes
// until a value is consumed. Slicing an array can expose its storage.
func fieldRead(x ast.Expr, parents []ast.Node) bool {
	for _, parent := range slices.Backward(parents) {
		switch u := parent.(type) {
		case *ast.CallExpr, *ast.BinaryExpr, *ast.ReturnStmt, *ast.IfStmt, *ast.ForStmt, *ast.SwitchStmt:
			return true
		case *ast.RangeStmt:
			return u.X == x
		case *ast.AssignStmt:
			return slices.Contains(u.Rhs, x)
		case *ast.UnaryExpr:
			return u.Op != token.AND
		case *ast.ParenExpr:
			x = u
		case *ast.IndexExpr:
			if u.Index == x {
				return true
			}
			x = u
		default:
			return false
		}
	}
	return false
}
