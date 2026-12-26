package main

import (
	"go/ast"
	"go/token"
	"go/types"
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
		return fn.Recv == nil && native[fn.Name.Name] && !compilerDirective(fn)
	})
	if s == nil {
		return
	}
	for fn, stmts := range s.bodies {
		if _, once := callbackUsage(&ast.BlockStmt{List: stmts}, fn.Signature().Params(), s.Info); once {
			if d.callOnce == nil {
				d.callOnce = make(map[string]bool)
			}
			d.callOnce[path+"."+fn.Name()] = true
		}
	}
}
