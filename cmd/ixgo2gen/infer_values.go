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
	for name, typ := range exportedObjects[*types.TypeName](pkg) {
		if name == c.root || name == c.base || slices.Contains(g.Exclude, "New"+name) ||
			shared != nil && (shared.hasType(name) || shared.decls["New"+name] == token.FUNC) {
			continue
		}
		ctor, _ := pkg.Scope().Lookup("New" + name).(*types.Func)
		t, ok := types.Unalias(typ.Type()).(*types.Named)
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
		index := exports.valueIndex(t.Obj().Pkg().Path())
		if obj.Clone == "" && index.transparent(t) && exports.valueDecls(pkg.Path())[ctor.Name()].constructs(t, ctor) {
			boxes = append(boxes, name)
		}
		obj.Value = true
		obj.Mutating = index.funcs.writebacks(t, set)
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
	return st.NumFields() == 1 && types.Identical(st.Field(0).Type(), anyType) &&
		payloadConstructor(ctor, t) && raw != nil && payloadGetter(raw.Obj().(*types.Func), t) &&
		setter != nil && payloadSetter(setter.Obj().(*types.Func), t)
}

type valueIndex struct {
	funcs      valueDecls
	shadowed   map[string]bool
	incomplete bool
}

type valueDecls map[string]valueDecl

type valueDecl struct {
	*ast.FuncDecl
	imports []*ast.ImportSpec
}

func (exports exportFiles) valueDecls(path string) valueDecls {
	return exports.valueIndex(path).funcs
}

// Read the same target files as go list, once per defining package. Missing
// source disables unboxing and forces pointer methods to write back.
func (exports exportFiles) valueIndex(path string) valueIndex {
	if d, ok := exports.decls[path]; ok {
		return d
	}
	d := valueIndex{funcs: make(valueDecls), shadowed: make(map[string]bool)}
	for _, name := range exports.GoFiles[path] {
		src, err := exports.Source(path, name, "")
		if err != nil {
			d.incomplete = true
			continue
		}
		for _, decl := range src.Tree.Decls {
			switch x := decl.(type) {
			case *ast.FuncDecl:
				key := x.Name.Name
				if x.Recv != nil {
					key = receiverName(x.Recv) + "." + key
				} else {
					d.record(x.Name)
				}
				if x.Body != nil {
					d.funcs[key] = valueDecl{x, src.Tree.Imports}
				}
			case *ast.GenDecl:
				for _, spec := range x.Specs {
					switch spec := spec.(type) {
					case *ast.ValueSpec:
						for _, id := range spec.Names {
							d.record(id)
						}
					case *ast.TypeSpec:
						d.record(spec.Name)
					}
				}
			}
		}
	}
	exports.decls[path] = d
	return d
}

// Export data can omit package declarations shadowing predeclared names.
func (d valueIndex) record(id *ast.Ident) {
	if types.Universe.Lookup(id.Name) != nil {
		d.shadowed[id.Name] = true
	}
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

func isSelector(expr ast.Expr, recv, name string) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	return ok && isIdent(sel.X, recv) && sel.Sel.Name == name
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
	if fn.FuncDecl == nil || param(fn.Type.Results) != "" {
		return false
	}
	callee, arg := unaryCall(singleReturn(fn.Body.List))
	if !isIdent(arg, param(fn.Type.Params)) {
		return false
	}
	for _, imp := range fn.imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if path == t.Obj().Pkg().Path() {
			alias := t.Obj().Pkg().Name()
			if imp.Name != nil {
				alias = imp.Name.Name
			}
			return alias != param(fn.Type.Params) && isSelector(callee, alias, "New"+t.Obj().Name())
		}
	}
	return false
}

// The optimized representation bypasses both NewT and Set. Accept only
// direct implementations, or a pair of package functions whose bodies prove
// that NewT stores exactly one unwrapped value.
func (index valueIndex) transparent(t *types.Named) bool {
	d, name := index.funcs, t.Obj().Name()
	field := t.Underlying().(*types.Struct).Field(0).Name()
	get := d[name+".Raw"].FuncDecl
	ctor, set := d["New"+name], d[name+".Set"]
	if index.incomplete || index.shadowed["nil"] || get == nil || !ctor.unary(t, t) {
		return false
	}
	if !isSelector(singleReturn(get.Body.List), param(get.Recv), field) {
		return false
	}
	if ctor.unboxes(t, field) {
		return set.replaces("New"+name, "")
	}
	input := param(ctor.Type.Params)
	store, inner := d.helper(singleReturn(ctor.Body.List), input)
	peel, arg := d.helper(inner, input)
	if !isIdent(arg, input) || !store.unary(t, t) || !store.literal(singleReturn(store.Body.List), t, field) {
		return false
	}
	return peel.unary(t, anyType) && peel.unboxes(t, "") &&
		(set.replaces(peel.Name.Name, field) || set.replaces(ctor.Name.Name, ""))
}

// An identifier resolves to the package declaration when the only local
// binding is the argument. Exclude named results, type parameters and varargs.
func (fn valueDecl) unary(t *types.Named, result types.Type) bool {
	return fn.FuncDecl != nil && fn.Type.TypeParams == nil && param(fn.Type.Params) != "" &&
		fn.Type.Results.NumFields() == 1 && param(fn.Type.Results) == "" &&
		payloadTypeExpr(fn.Type.Params.List[0].Type, t, anyType) &&
		payloadTypeExpr(fn.Type.Results.List[0].Type, t, result)
}

func payloadTypeExpr(expr ast.Expr, t *types.Named, want types.Type) bool {
	if iface, ok := expr.(*ast.InterfaceType); ok {
		return want == anyType && iface.Methods.NumFields() == 0
	}
	id, ok := expr.(*ast.Ident)
	if !ok {
		return false
	}
	_, obj := t.Obj().Pkg().Scope().LookupParent(id.Name, token.NoPos)
	typ, ok := obj.(*types.TypeName)
	return ok && types.Identical(typ.Type(), want)
}

func unaryCall(expr ast.Expr) (callee, arg ast.Expr) {
	if call, ok := expr.(*ast.CallExpr); ok && len(call.Args) == 1 && !call.Ellipsis.IsValid() {
		return call.Fun, call.Args[0]
	}
	return nil, nil
}

func (d valueDecls) helper(expr ast.Expr, local string) (valueDecl, ast.Expr) {
	callee, arg := unaryCall(expr)
	if id, ok := callee.(*ast.Ident); ok && id.Name != local {
		return d[id.Name], arg
	}
	return valueDecl{}, nil
}

// Both forms test the exact concrete type. A pointer or another type with
// a Raw method must pass through unchanged.
func (fn valueDecl) unboxes(t *types.Named, field string) bool {
	if len(fn.Body.List) != 2 {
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
	if !ok || !isIdent(test.X, arg) || !payloadTypeExpr(test.Type, t, t) ||
		!isIdent(check.Cond, init.Lhs[1].(*ast.Ident).Name) {
		return false
	}
	box := init.Lhs[0].(*ast.Ident).Name
	hit, miss := singleReturn(check.Body.List), singleReturn(fn.Body.List[1:])
	if field != "" {
		return isIdent(hit, box) && fn.literal(miss, t, field)
	}
	raw, ok := hit.(*ast.CallExpr)
	return ok && len(raw.Args) == 0 && isSelector(raw.Fun, box, "Raw") && isIdent(miss, arg)
}

func (fn valueDecl) literal(expr ast.Expr, t *types.Named, field string) bool {
	lit, ok := expr.(*ast.CompositeLit)
	if !ok || !payloadTypeExpr(lit.Type, t, t) || len(lit.Elts) != 1 {
		return false
	}
	value := lit.Elts[0]
	if kv, ok := value.(*ast.KeyValueExpr); ok {
		if !isIdent(kv.Key, field) {
			return false
		}
		value = kv.Value
	}
	return isIdent(value, param(fn.Type.Params))
}

// Accept either a guarded assignment or an early return on a nil receiver.
func (fn valueDecl) replaces(helper, field string) bool {
	if fn.FuncDecl == nil || len(fn.Body.List) == 0 {
		return false
	}
	guard, ok := fn.Body.List[0].(*ast.IfStmt)
	if !ok || guard.Init != nil || guard.Else != nil || len(guard.Body.List) != 1 {
		return false
	}
	recv, arg := param(fn.Recv), param(fn.Type.Params)
	cond, ok := guard.Cond.(*ast.BinaryExpr)
	if !ok || !isIdent(cond.X, recv) || !isIdent(cond.Y, "nil") || arg == "nil" || recv == "nil" {
		return false
	}
	stmt := guard.Body.List[0]
	if ret, ok := stmt.(*ast.ReturnStmt); ok && len(ret.Results) == 0 && cond.Op == token.EQL && len(fn.Body.List) == 2 {
		stmt = fn.Body.List[1]
	} else if cond.Op != token.NEQ || len(fn.Body.List) != 1 {
		return false
	}
	assign, ok := stmt.(*ast.AssignStmt)
	if !ok || assign.Tok != token.ASSIGN || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
		return false
	}
	callee, input := unaryCall(assign.Rhs[0])
	if !isIdent(callee, helper) || helper == recv || helper == arg || !isIdent(input, arg) {
		return false
	}
	if field == "" {
		dst, ok := assign.Lhs[0].(*ast.StarExpr)
		return ok && isIdent(dst.X, recv)
	}
	return isSelector(assign.Lhs[0], recv, field)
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
	for _, fn := range exportedMethods(set) {
		if _, ptr := types.Unalias(fn.Signature().Recv().Type()).(*types.Pointer); ptr && !readOnly(fn.Name()) {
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
	expr, parents := stack[len(stack)-1], stack[:len(stack)-1]
	if deref, ok := expr.(*ast.StarExpr); ok {
		return valueRead(deref, parents)
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.X != id {
		return false
	}
	use := parents[len(parents)-1]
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
	return valueRead(sel, parents)
}

// Follow parentheses and indexes until a use consumes the value. A method
// selector can take its address implicitly and an array slice exposes storage.
func valueRead(x ast.Expr, parents []ast.Node) bool {
	for _, parent := range slices.Backward(parents) {
		switch u := parent.(type) {
		case *ast.CallExpr, *ast.BinaryExpr, *ast.ReturnStmt, *ast.ValueSpec, *ast.IfStmt, *ast.ForStmt, *ast.SwitchStmt:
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
