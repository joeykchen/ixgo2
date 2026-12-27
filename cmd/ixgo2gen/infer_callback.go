package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
)

// The native signature must work without an object or handle adapter.
// The body is checked separately against the selected host dependencies.
func scriptCommand(fn *types.Func) bool {
	if !hasCallback(fn) {
		return false
	}
	_, err := plainSignature(fn.Signature(), true)
	return err == nil
}

// Specialize only a transparent call into the host's own internal package.
// Forward every parameter once, in order. Additional arguments must be
// static package functions or parameterless factories evaluated once.
func (d *sourceDiscovery) delegateBody(body *ast.BlockStmt, fn *types.Func, info *types.Info) *ast.BlockStmt {
	sig := fn.Signature()
	if len(body.List) != 1 || sig.Results().Len() != 0 || sig.Variadic() {
		return nil
	}
	call := callStatement(body.List[0])
	if call == nil || len(call.Args) < sig.Params().Len() {
		return nil
	}
	alias, target := packageFunction(info, call.Fun)
	if target == nil || !strings.HasPrefix(target.Pkg().Path(), fn.Pkg().Path()+"/internal/") {
		return nil
	}
	dep := target.Pkg().Path()
	if d.automatic[dep] != nil || d.exports.archives[dep] != "" {
		return nil
	}
	if d.helpers == nil {
		d.helpers = d.exports.sourcesFor(func(f *ast.FuncDecl) bool {
			return f.Recv == nil && f.Type.Results.NumFields() == 0
		})
	}
	s := d.helpers(dep)
	if s == nil {
		return nil
	}
	helper, _ := s.pkg.Scope().Lookup(target.Name()).(*types.Func)
	if s.bodies[helper] == nil || helper.Signature().Variadic() {
		return nil
	}
	params := helper.Signature().Params()
	if params.Len() != len(call.Args) {
		return nil
	}
	if sync, _ := callbackUsage(s.bodies[helper], params, s.Info); !sync {
		return nil
	}
	replace := make(map[types.Object]string)
	reserved := map[string]bool{alias: true}
	var setup strings.Builder
	for j, arg := range call.Args {
		param := params.At(j)
		if j < sig.Params().Len() {
			v := sig.Params().At(j)
			if reference(info, arg) != v || !types.Identical(param.Type(), v.Type()) {
				return nil
			}
			replace[param], reserved[v.Name()] = v.Name(), true
		} else if factory, ok := ast.Unparen(arg).(*ast.CallExpr); ok {
			name, f := packageFunction(info, factory.Fun)
			if len(factory.Args) != 0 || f == nil || !actionFactory(f.Signature()) || !types.Identical(param.Type(), actionType) {
				return nil
			}
			local := param.Name()
			if reserved[local] || local == name {
				return nil
			}
			replace[param], reserved[name], reserved[local] = local, true, true
			setup.WriteString(local + " := " + name + "." + f.Name() + "()\n")
		} else {
			name, f := packageFunction(info, arg)
			if f == nil || !types.Identical(f.Type(), param.Type()) {
				return nil
			}
			replace[param], reserved[name] = name+"."+f.Name(), true
		}
	}
	return d.specialize(s, helper, alias, replace, reserved, setup.String())
}

func (d *sourceDiscovery) specialize(s *nativeSource, helper *types.Func, alias string, replace map[types.Object]string, reserved map[string]bool, setup string) *ast.BlockStmt {
	decl := s.bodies[helper]
	file := d.filename(helper)
	src, err := d.exports.Source(s.pkg.Path(), file, "")
	if err != nil || decl.Pos() < src.Tree.FileStart || decl.End() > src.Tree.FileEnd {
		return nil
	}
	// Substitute by object identity, never by spelling. Reject captures,
	// private state and dependencies outside the original import scope.
	var buf strings.Builder
	buf.WriteString("func(){")
	buf.WriteString(setup)
	start, from := src.Tree.FileStart, decl.Lbrace+1
	for n := range ast.Preorder(decl) {
		id, ok := n.(*ast.Ident)
		if !ok {
			continue
		}
		obj := s.Uses[id]
		text := replace[obj]
		if text == "" {
			if reserved[id.Name] {
				return nil
			}
			if obj == nil || obj.Parent() == types.Universe {
				continue
			}
			if obj.Pkg() != s.pkg {
				return nil
			}
			if obj.Parent() != s.pkg.Scope() {
				continue
			}
			if _, ok := obj.(*types.Func); !ok || !obj.Exported() || obj == helper {
				return nil
			}
			text = alias + "." + obj.Name()
		}
		buf.Write(src.Data[from-start : id.Pos()-start])
		buf.WriteString(text)
		from = id.End()
	}
	buf.Write(src.Data[from-start : decl.End()-start])
	body, err := parser.ParseExprFrom(d.exports.Positions, file, buf.String(), parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	return body.(*ast.FuncLit).Body
}

func packageFunction(info *types.Info, expr ast.Expr) (string, *types.Func) {
	sel, ok := ast.Unparen(expr).(*ast.SelectorExpr)
	if !ok {
		return "", nil
	}
	pkg, ok := reference(info, sel.X).(*types.PkgName)
	if !ok {
		return "", nil
	}
	fn, _ := info.Uses[sel.Sel].(*types.Func)
	return pkg.Name(), fn
}

// Require a direct call of each block. A nil check is the only other allowed
// use. A callback passed on, saved or captured belongs to the native host.
func callbackUsage(body *ast.BlockStmt, params *types.Tuple, info *types.Info) (synchronous, once bool) {
	called := make(map[types.Object]bool)
	for arg := range params.Variables() {
		if _, ok := types.Unalias(arg.Type()).(*types.Signature); ok {
			called[arg] = false
		}
	}
	// Visit only the synchronous body. Uses from a nested closure
	// still occur in info.Uses and will fail the check.
	allowed := make(map[ast.Expr]bool)
	async := false
	once = len(called) == 1
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.ForStmt, *ast.RangeStmt:
			once = false
		case *ast.BranchStmt:
			if x.Tok == token.GOTO {
				once = false
			}
		case *ast.GoStmt:
			async = true
			return false
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			allowed[ast.Unparen(x.Fun)] = true
		case *ast.BinaryExpr:
			if x.Op == token.EQL || x.Op == token.NEQ {
				// Go permits a function value to be compared only with nil.
				allowed[ast.Unparen(x.X)] = false
				allowed[ast.Unparen(x.Y)] = false
			}
		}
		return true
	})
	// A private-package check can include many other functions. Walk
	// this body, including nested closures, for disallowed references.
	for node := range ast.Preorder(body) {
		id, ok := node.(*ast.Ident)
		if !ok {
			continue
		}
		obj := info.Uses[id]
		if seen, block := called[obj]; block {
			direct, ok := allowed[id]
			if !ok {
				return false, false
			}
			if seen && direct {
				once = false
			}
			called[obj] = seen || direct
		}
	}
	for _, seen := range called {
		if !seen {
			return false, false
		}
	}
	return !async, !async && once
}

// Resolve skipped functions against private package state without adding
// any private symbols to the generated script interface.
func (d *sourceDiscovery) inferOnce(path string, native map[string]bool) {
	s := d.exports.nativeBodies(path, func(fn *ast.FuncDecl) bool {
		return fn.Recv == nil && native[fn.Name.Name]
	})
	if s == nil {
		return
	}
	for fn, body := range s.bodies {
		if _, once := callbackUsage(body, fn.Signature().Params(), s.Info); once {
			if d.callOnce == nil {
				d.callOnce = make(map[string]bool)
			}
			d.callOnce[path+"."+fn.Name()] = true
		}
	}
}
