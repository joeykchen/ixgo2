package main

import (
	"go/ast"
	"go/build/constraint"
	"go/constant"
	"go/token"
	"go/types"
	"slices"

	"github.com/joeykchen/ixgo2/internal/sourcefs"
)

// Use a method only once. Two equivalent scopes may share a signal, but
// the linker gives every exit a single owner.
func (c *classExport) inferExits(exports exportFiles, files []*ast.File, info *types.Info) {
	type candidate struct {
		name   string
		signal types.TypeAndValue
	}
	var scopes []candidate
	guards := make(map[string]*nativeSource)
	for _, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !fn.Name.IsExported() {
				continue
			}
			guard := recoveryGuard(fn, info)
			if guard == nil {
				continue
			}
			path := guard.Pkg().Path()
			if _, ok := guards[path]; !ok {
				guards[path] = exports.nativeSource(path)
			}
			if signal := guards[path].signal(guard.Name()); signal.Value != nil {
				scopes = append(scopes, candidate{fn.Name.Name, signal})
			}
		}
	}
	if len(scopes) == 0 {
		return
	}
	host := exports.nativeSource(c.path)
	if host == nil {
		return
	}
	methods := func(name string) *types.MethodSet {
		return types.NewMethodSet(types.NewPointer(host.pkg.Scope().Lookup(name).Type()))
	}
	work := methods(c.base)
	for sel, method := range exportedMethods(methods(c.root)) {
		for _, scope := range scopes {
			code := host.exitCode(sel, scope.signal)
			if code != nil && code == host.exitCode(work.Lookup(nil, method.Name()), scope.signal) {
				c.exits = append(c.exits, classExit{scope: scope.name, method: method.Name(), code: code.Name(), inferred: true})
				break
			}
		}
	}
}

// Resolve private declarations in the original target package. Go list
// already checked it, so keep every declaration but skip unrelated bodies.
// Never modify the trees shared with source projection and emission.
type nativeSource struct {
	*types.Info
	pkg    *types.Package
	bodies map[*types.Func][]ast.Stmt
}

func (exports exportFiles) nativeSource(path string) *nativeSource {
	var files []*ast.File
	var candidates []*ast.FuncDecl
	for _, name := range exports.GoFiles[path] {
		src, err := exports.Source(path, name, "")
		if err != nil {
			return nil
		}
		file := *src.Tree
		file.Decls = slices.Clone(file.Decls)
		portable := portableBody(name, &file)
		for i, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Type.TypeParams != nil || fn.Name.Name == "init" {
				continue
			}
			if portable && fn.Name.IsExported() && fn.Type.Params.NumFields() == 1 &&
				(fn.Recv != nil && fn.Type.Results.NumFields() == 0 || fn.Recv == nil && singleReturn(fn.Body.List) != nil) {
				candidates = append(candidates, fn)
				continue
			}
			signature := *fn
			signature.Body = nil
			file.Decls[i] = &signature
		}
		files = append(files, &file)
	}
	if len(candidates) == 0 {
		return nil
	}
	info := &types.Info{
		Defs:       make(map[*ast.Ident]types.Object),
		Uses:       make(map[*ast.Ident]types.Object),
		Types:      make(map[ast.Expr]types.TypeAndValue),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	cfg := types.Config{Importer: exports, Sizes: exports.Sizes, DisableUnusedImportCheck: true}
	pkg, err := cfg.Check(path, exports.Positions, files, info)
	if err != nil {
		return nil
	}
	s := &nativeSource{info, pkg, make(map[*types.Func][]ast.Stmt)}
	for _, fn := range candidates {
		s.bodies[info.Defs[fn.Name].(*types.Func)] = fn.Body.List
	}
	return s
}

// A native launcher can run on a different target from its scripts.
// Do not assume a target-specific implementation is the one it linked.
func portableBody(name string, file *ast.File) bool {
	for _, group := range file.Comments {
		if group.Pos() > file.Package {
			break
		}
		for _, line := range group.List {
			if constraint.IsGoBuild(line.Text) || constraint.IsPlusBuild(line.Text) {
				return false
			}
		}
	}
	// With no platform selected, MatchSource rejects GOOS/GOARCH suffixes.
	ok, _ := (sourcefs.Context{}).MatchSource(name, nil)
	return ok
}

func reference(info *types.Info, expr ast.Expr) types.Object {
	id, _ := ast.Unparen(expr).(*ast.Ident)
	return info.Uses[id]
}

func comparison(info *types.Info, expr ast.Expr, op token.Token, left types.Object) ast.Expr {
	if test, ok := ast.Unparen(expr).(*ast.BinaryExpr); ok && test.Op == op && reference(info, test.X) == left {
		return ast.Unparen(test.Y)
	}
	return nil
}

// A predicate may only compare its argument against one constant.
func (s *nativeSource) signal(name string) types.TypeAndValue {
	if s == nil {
		return types.TypeAndValue{}
	}
	fn, ok := s.pkg.Scope().Lookup(name).(*types.Func)
	if !ok || !tupleMatches(fn.Signature().Params(), anyType) || !tupleMatches(fn.Signature().Results(), types.Typ[types.Bool]) {
		return types.TypeAndValue{}
	}
	return s.Types[comparison(s.Info, singleReturn(s.bodies[fn]), token.EQL, fn.Signature().Params().At(0))]
}

// The link guard proves a non-nil handle. A promoted method must also
// have an unbroken chain of embedded values, with no nil indirection.
func valueReceiver(sel *types.Selection) bool {
	typ := sel.Recv().(*types.Pointer).Elem()
	for _, idx := range sel.Index()[:len(sel.Index())-1] {
		st, ok := typ.Underlying().(*types.Struct)
		if !ok {
			return false
		}
		typ = st.Field(idx).Type()
	}
	_, ok := typ.Underlying().(*types.Struct)
	return ok
}

func (s *nativeSource) exitCode(sel *types.Selection, signal types.TypeAndValue) *types.Const {
	if sel == nil || !valueReceiver(sel) {
		return nil
	}
	fn := sel.Obj().(*types.Func)
	sig := fn.Signature()
	if sig.Params().Len() != 1 || sig.Results().Len() != 0 {
		return nil
	}
	arg := sig.Params().At(0)
	for _, stmt := range s.bodies[fn] {
		// A direct field read on the non-nil receiver has no effects.
		if _, rhs := shortDecl(stmt, s.Info); rhs != nil {
			field, _ := rhs.(*ast.SelectorExpr)
			if f := s.Selections[field]; f == nil || f.Kind() != types.FieldVal || len(f.Index()) != 1 || reference(s.Info, field.X) != sig.Recv() {
				return nil
			}
			continue
		}
		test, ok := stmt.(*ast.IfStmt)
		if !ok || test.Init != nil || len(test.Body.List) == 0 {
			return nil
		}
		name := comparison(s.Info, test.Cond, token.EQL, arg)
		code, ok := reference(s.Info, name).(*types.Const)
		if !ok || !code.Exported() || code.Parent() != s.pkg.Scope() || !types.Identical(code.Type(), arg.Type()) || !types.Identical(code.Type().Underlying(), types.Typ[types.Int]) {
			return nil
		}
		got := s.Types[panicArgument(s.Info, test.Body.List[0])]
		if got.Value != nil && types.Identical(types.Default(got.Type), types.Default(signal.Type)) && constant.Compare(got.Value, token.EQL, signal.Value) {
			return code
		}
		break
	}
	return nil
}

func panicArgument(info *types.Info, stmt ast.Stmt) ast.Expr {
	if x, ok := stmt.(*ast.ExprStmt); ok {
		callee, arg := unaryCall(x.X)
		if reference(info, callee) == types.Universe.Lookup("panic") {
			return arg
		}
	}
	return nil
}

// A direct call may have a nil guard and a completion flag, so panic(nil)
// can be distinguished from an ordinary return. Verify their bindings too.
func recoveryGuard(decl *ast.FuncDecl, info *types.Info) *types.Func {
	fn := scopeFunction(decl, info)
	if fn == nil {
		return nil
	}
	callback := fn.Signature().Params().At(0)
	body := decl.Body.List
	if len(body) < 2 {
		return nil
	}
	if guard, ok := body[0].(*ast.IfStmt); ok {
		rhs := comparison(info, guard.Cond, token.EQL, callback)
		if guard.Init != nil || guard.Else != nil || reference(info, rhs) != types.Universe.Lookup("nil") || len(guard.Body.List) != 1 {
			return nil
		}
		if _, ok := guard.Body.List[0].(*ast.ReturnStmt); !ok {
			return nil
		}
		body = body[1:]
	}
	var flag types.Object
	if len(body) == 4 {
		lhs, rhs := shortDecl(body[0], info)
		if lhs == nil || reference(info, rhs) != types.Universe.Lookup("false") {
			return nil
		}
		end, ok := body[3].(*ast.AssignStmt)
		if !ok || end.Tok != token.ASSIGN || len(end.Lhs) != 1 || len(end.Rhs) != 1 || reference(info, end.Lhs[0]) != lhs || reference(info, end.Rhs[0]) != types.Universe.Lookup("true") {
			return nil
		}
		flag, body = lhs, body[1:3]
	}
	if len(body) != 2 {
		return nil
	}
	d, ok := body[0].(*ast.DeferStmt)
	if !ok || len(d.Call.Args) != 0 {
		return nil
	}
	handler, ok := ast.Unparen(d.Call.Fun).(*ast.FuncLit)
	if !ok || handler.Type.Params.NumFields() != 0 || handler.Type.Results.NumFields() != 0 {
		return nil
	}
	run, ok := body[1].(*ast.ExprStmt)
	if !ok || !directCall(run.X, info, callback) {
		return nil
	}
	return recoveryPredicate(info, handler.Body, flag)
}

func recoveryPredicate(info *types.Info, body *ast.BlockStmt, flag types.Object) *types.Func {
	catch := onlyIf(body)
	if flag != nil {
		if catch == nil || catch.Init != nil || reference(info, negated(catch.Cond)) != flag {
			return nil
		}
		catch = onlyIf(catch.Body)
	}
	if catch == nil || len(catch.Body.List) != 1 {
		return nil
	}
	value, source := shortDecl(catch.Init, info)
	if value == nil || !directCall(source, info, types.Universe.Lookup("recover")) || reference(info, panicArgument(info, catch.Body.List[0])) != value {
		return nil
	}
	cond := ast.Unparen(catch.Cond)
	if both, ok := cond.(*ast.BinaryExpr); ok {
		if both.Op != token.LAND || reference(info, comparison(info, both.X, token.NEQ, value)) != types.Universe.Lookup("nil") {
			return nil
		}
		cond = both.Y
	}
	callee, arg := unaryCall(negated(cond))
	helper, ok := callee.(*ast.SelectorExpr)
	if !ok || reference(info, arg) != value {
		return nil
	}
	pred, ok := info.Uses[helper.Sel].(*types.Func)
	if !ok || pred.Pkg() == nil || pred.Parent() != pred.Pkg().Scope() || !pred.Exported() {
		return nil
	}
	return pred
}

func negated(expr ast.Expr) ast.Expr {
	if x, ok := ast.Unparen(expr).(*ast.UnaryExpr); ok && x.Op == token.NOT {
		return ast.Unparen(x.X)
	}
	return nil
}

func directCall(expr ast.Expr, info *types.Info, fn types.Object) bool {
	call, ok := expr.(*ast.CallExpr)
	return ok && len(call.Args) == 0 && reference(info, call.Fun) == fn
}

func onlyIf(body *ast.BlockStmt) *ast.IfStmt {
	if len(body.List) == 1 {
		if cond, ok := body.List[0].(*ast.IfStmt); ok && cond.Else == nil {
			return cond
		}
	}
	return nil
}

func shortDecl(stmt ast.Stmt, info *types.Info) (types.Object, ast.Expr) {
	if a, ok := stmt.(*ast.AssignStmt); ok && a.Tok == token.DEFINE && len(a.Lhs) == 1 && len(a.Rhs) == 1 {
		if id, ok := a.Lhs[0].(*ast.Ident); ok {
			return info.Defs[id], a.Rhs[0]
		}
	}
	return nil, nil
}
