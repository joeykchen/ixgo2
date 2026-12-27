package compiler

import (
	"go/ast"
	"go/types"

	"golang.org/x/tools/go/types/typeutil"
)

// Each fresh iterator result points to its stop object. Only the stop
// maps to itself. Invalidating that entry disqualifies the whole pair.
type localPulls map[types.Object]types.Object

func (p *localPulls) declare(info *types.Info, nextID, stopID *ast.Ident, rhs ast.Expr) {
	call, ok := ast.Unparen(rhs).(*ast.CallExpr)
	if !ok {
		return
	}
	fn := typeutil.StaticCallee(info, call)
	if fn == nil || fn.Pkg() == nil || fn.Pkg().Path() != "iter" || (fn.Name() != "Pull" && fn.Name() != "Pull2") {
		return
	}
	next, stop := info.Defs[nextID], info.Defs[stopID]
	if next == nil || stop == nil || stop.Parent() == stop.Pkg().Scope() {
		return
	}
	if *p == nil {
		*p = make(localPulls)
	}
	(*p)[next], (*p)[stop] = stop, stop
}

// Saving, capturing, overwriting or spawning either result can give
// another invocation access to the producer after its creator is gone.
func (p localPulls) use(obj types.Object, id *ast.Ident, parents []ast.Node, captured bool) {
	stop := p[obj]
	if stop == nil {
		return
	}
	for i := len(parents) - 1; i > 0 && !captured; i-- {
		if _, ok := parents[i].(*ast.ParenExpr); ok {
			continue
		}
		call, ok := parents[i].(*ast.CallExpr)
		_, spawned := parents[i-1].(*ast.GoStmt)
		if ok && !spawned && ast.Unparen(call.Fun) == id {
			return
		}
		break
	}
	delete(p, stop)
}

func (p localPulls) owns(stop types.Object) bool {
	return stop != nil && p[stop] == stop
}
