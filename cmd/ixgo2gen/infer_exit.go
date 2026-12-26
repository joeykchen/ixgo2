package main

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
)

// Only inspect native bodies when a selected source function actually
// recovers a signal. Unlike the script projection, the native check has
// to resolve *all* names, including private fields and shadowed builtins.
type nativeSource struct {
	*types.Info
	pkg   *types.Package
	funcs map[*types.Func]*ast.FuncDecl
}

func (exports exportFiles) nativeSource(path string) *nativeSource {
	var files []*ast.File
	for _, name := range exports.GoFiles[path] {
		src, err := exports.Source(path, name, "")
		if err != nil {
			return nil
		}
		files = append(files, src.Tree)
	}
	if len(files) == 0 {
		return nil
	}
	info := &types.Info{
		Defs:       make(map[*ast.Ident]types.Object),
		Uses:       make(map[*ast.Ident]types.Object),
		Types:      make(map[ast.Expr]types.TypeAndValue),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	cfg := types.Config{Importer: exports, Sizes: exports.Sizes}
	pkg, err := cfg.Check(path, exports.Positions, files, info)
	if err != nil {
		return nil
	}
	s := &nativeSource{info, pkg, make(map[*types.Func]*ast.FuncDecl)}
	for _, file := range files {
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
				s.funcs[info.Defs[fn.Name].(*types.Func)] = fn
			}
		}
	}
	return s
}

func refers(info *types.Info, expr ast.Expr, obj types.Object) bool {
	id, ok := ast.Unparen(expr).(*ast.Ident)
	return ok && obj != nil && info.Uses[id] == obj
}

// Require a pure predicate of the recovered interface and a constant.
// Comparing names or printed values would conflate different named types.
func (s *nativeSource) catches(name string, signal types.TypeAndValue) bool {
	fn, ok := s.pkg.Scope().Lookup(name).(*types.Func)
	if !ok || !tupleMatches(fn.Signature().Params(), anyType) || !tupleMatches(fn.Signature().Results(), types.Typ[types.Bool]) {
		return false
	}
	decl := s.funcs[fn]
	if decl == nil {
		return false
	}
	eq, ok := singleReturn(decl.Body.List).(*ast.BinaryExpr)
	if !ok || eq.Op != token.EQL || !refers(s.Info, eq.X, fn.Signature().Params().At(0)) {
		return false
	}
	want := s.Types[eq.Y]
	return want.Value != nil && types.Identical(types.Default(want.Type), types.Default(signal.Type)) && constant.Compare(want.Value, token.EQL, signal.Value)
}

// The link guard proves a non-nil receiver. Every promoted field must
// still be embedded by value, or selection could panic before the signal.
func (s *nativeSource) exitBranch(sel *types.Selection) (*types.Const, types.TypeAndValue) {
	var none types.TypeAndValue
	if sel == nil {
		return nil, none
	}
	fn := sel.Obj().(*types.Func)
	decl := s.funcs[fn]
	if decl == nil || fn.Signature().Params().Len() != 1 || fn.Signature().Results().Len() != 0 {
		return nil, none
	}
	typ := sel.Recv().(*types.Pointer).Elem()
	for _, idx := range sel.Index()[:len(sel.Index())-1] {
		st, ok := typ.Underlying().(*types.Struct)
		if !ok {
			return nil, none
		}
		typ = st.Field(idx).Type()
		if _, ok := typ.Underlying().(*types.Struct); !ok {
			return nil, none
		}
	}
	param := fn.Signature().Params().At(0)
	stmts := decl.Body.List
	for _, stmt := range stmts {
		// A direct field read on the validated receiver cannot call user code.
		if a, ok := stmt.(*ast.AssignStmt); ok && a.Tok == token.DEFINE && len(a.Rhs) == 1 {
			field, ok := a.Rhs[0].(*ast.SelectorExpr)
			if !ok || !refers(s.Info, field.X, fn.Signature().Recv()) || s.Selections[field] == nil || s.Selections[field].Kind() != types.FieldVal || len(s.Selections[field].Index()) != 1 {
				return nil, none
			}
			continue
		}
		test, ok := stmt.(*ast.IfStmt)
		if !ok || test.Init != nil || len(test.Body.List) == 0 {
			break
		}
		cond, ok := test.Cond.(*ast.BinaryExpr)
		if !ok || cond.Op != token.EQL || !refers(s.Info, cond.X, param) {
			break
		}
		id, ok := ast.Unparen(cond.Y).(*ast.Ident)
		if !ok {
			break
		}
		code, ok := s.Uses[id].(*types.Const)
		if !ok || !code.Exported() || code.Parent() != s.pkg.Scope() || !types.Identical(code.Type(), param.Type()) || !types.Identical(code.Type().Underlying(), types.Typ[types.Int]) {
			break
		}
		first, ok := test.Body.List[0].(*ast.ExprStmt)
		if !ok {
			break
		}
		callee, arg := unaryCall(first.X)
		if refers(s.Info, callee, types.Universe.Lookup("panic")) && s.Types[arg].Value != nil {
			return code, s.Types[arg]
		}
		break
	}
	return nil, none
}

// A scope may check its callback for nil and use a completion flag to
// distinguish a panic(nil) from an ordinary return. The callback must run
// directly after installing the deferred handler.
func recoveryGuard(decl *ast.FuncDecl, info *types.Info) *types.Func {
	fn, ok := info.Defs[decl.Name].(*types.Func)
	if !ok || decl.Recv != nil || decl.Body == nil || !decl.Name.IsExported() || decl.Type.TypeParams != nil || fn.Signature().Params().Len() != 1 || fn.Signature().Results().Len() != 0 {
		return nil
	}
	callback := fn.Signature().Params().At(0)
	sig, ok := types.Unalias(callback.Type()).(*types.Signature)
	if !ok || sig.Params().Len() != 0 || sig.Results().Len() != 0 {
		return nil
	}
	body := decl.Body.List
	if len(body) < 2 {
		return nil
	}
	if guard, ok := body[0].(*ast.IfStmt); ok {
		eq, ok := guard.Cond.(*ast.BinaryExpr)
		if guard.Init != nil || guard.Else != nil || !ok || eq.Op != token.EQL || !refers(info, eq.X, callback) || !refers(info, eq.Y, types.Universe.Lookup("nil")) || len(guard.Body.List) != 1 {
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
		if lhs == nil || !refers(info, rhs, types.Universe.Lookup("false")) {
			return nil
		}
		end, ok := body[3].(*ast.AssignStmt)
		if !ok || end.Tok != token.ASSIGN || len(end.Lhs) != 1 || len(end.Rhs) != 1 || !refers(info, end.Lhs[0], lhs) || !refers(info, end.Rhs[0], types.Universe.Lookup("true")) {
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
	catch := onlyIf(handler.Body)
	if flag != nil {
		if catch == nil || catch.Init != nil {
			return nil
		}
		test, ok := catch.Cond.(*ast.UnaryExpr)
		if !ok || test.Op != token.NOT || !refers(info, test.X, flag) {
			return nil
		}
		catch = onlyIf(catch.Body)
	}
	if catch == nil || len(catch.Body.List) != 1 {
		return nil
	}
	value, source := shortDecl(catch.Init, info)
	if value == nil || !directCall(source, info, types.Universe.Lookup("recover")) {
		return nil
	}
	raise, ok := catch.Body.List[0].(*ast.ExprStmt)
	if !ok {
		return nil
	}
	panicFn, raised := unaryCall(raise.X)
	if !refers(info, panicFn, types.Universe.Lookup("panic")) || !refers(info, raised, value) {
		return nil
	}
	cond := ast.Unparen(catch.Cond)
	if both, ok := cond.(*ast.BinaryExpr); ok {
		guard, ok := ast.Unparen(both.X).(*ast.BinaryExpr)
		if !ok || both.Op != token.LAND || guard.Op != token.NEQ || !refers(info, guard.X, value) || !refers(info, guard.Y, types.Universe.Lookup("nil")) {
			return nil
		}
		cond = ast.Unparen(both.Y)
	}
	neg, ok := cond.(*ast.UnaryExpr)
	if !ok || neg.Op != token.NOT {
		return nil
	}
	callee, arg := unaryCall(ast.Unparen(neg.X))
	helper, ok := callee.(*ast.SelectorExpr)
	if !ok || !refers(info, arg, value) {
		return nil
	}
	pred, ok := info.Uses[helper.Sel].(*types.Func)
	if !ok || pred.Pkg() == nil || pred.Parent() != pred.Pkg().Scope() || !pred.Exported() {
		return nil
	}
	return pred
}

func directCall(expr ast.Expr, info *types.Info, fn types.Object) bool {
	call, ok := expr.(*ast.CallExpr)
	return ok && len(call.Args) == 0 && refers(info, call.Fun, fn)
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

func (c *classExport) inferExits(exports exportFiles, files []*ast.File, info *types.Info) {
	var host *nativeSource
	for _, file := range files {
		for _, decl := range file.Decls {
			scope, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			pred := recoveryGuard(scope, info)
			if pred == nil {
				continue
			}
			if host == nil {
				host = exports.nativeSource(c.path)
				if host == nil {
					return
				}
			}
			guard := exports.nativeSource(pred.Pkg().Path())
			if guard == nil {
				continue
			}
			methods := func(name string) *types.MethodSet {
				return types.NewMethodSet(types.NewPointer(host.pkg.Scope().Lookup(name).Type()))
			}
			work := methods(c.base)
			for sel, fn := range exportedMethods(methods(c.root)) {
				code, signal := host.exitBranch(sel)
				if code == nil || !guard.catches(pred.Name(), signal) {
					continue
				}
				other, signal := host.exitBranch(work.Lookup(nil, fn.Name()))
				if code != other || !guard.catches(pred.Name(), signal) {
					continue
				}
				c.exits = append(c.exits, classExit{scope: scope.Name.Name, method: fn.Name(), code: code.Name(), inferred: true})
			}
		}
	}
}
