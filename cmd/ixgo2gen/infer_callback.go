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
func synchronousCommand(body *ast.BlockStmt, params *types.Tuple, info *types.Info) bool {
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
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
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
	for id, obj := range info.Uses {
		if seen, block := called[obj]; block {
			direct, ok := allowed[id]
			if !ok {
				return false
			}
			called[obj] = seen || direct
		}
	}
	for _, seen := range called {
		if !seen {
			return false
		}
	}
	return !async
}
