package compiler

import (
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/types/typeutil"
)

// Both results must be fresh locals used only as callees. Saving either
// value, passing it to a worker or assigning over it invalidates the pair.
type localPulls map[types.Object]types.Object

func (p *localPulls) declare(info *types.Info, s *ast.AssignStmt) {
	if s.Tok != token.DEFINE || len(s.Lhs) != 2 || len(s.Rhs) != 1 {
		return
	}
	call, ok := ast.Unparen(s.Rhs[0]).(*ast.CallExpr)
	if !ok {
		return
	}
	fn, ok := typeutil.Callee(info, call).(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != "iter" || (fn.Name() != "Pull" && fn.Name() != "Pull2") {
		return
	}
	next, stop := info.Defs[s.Lhs[0].(*ast.Ident)], info.Defs[s.Lhs[1].(*ast.Ident)]
	if next == nil || stop == nil {
		return
	}
	if *p == nil {
		*p = make(localPulls)
	}
	(*p)[next], (*p)[stop] = stop, stop
}

func directPullCall(id *ast.Ident, stack []ast.Node) bool {
	call, ok := stack[len(stack)-1].(*ast.CallExpr)
	if !ok || call.Fun != id {
		return false
	}
	_, spawned := stack[len(stack)-2].(*ast.GoStmt)
	return !spawned
}
