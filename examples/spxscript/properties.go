package spxscript

import (
	"go/ast"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// In SPX a bare zero-argument host getter is a property read. Only change
// expressions unresolved by the parser, preserving names shadowed by locals.
// Call targets (including explicit getter calls) stay untouched.
func expandProperties(file *ast.File, bindings ixgo2.Bindings) {
	getters := map[string]bool{}
	for name, v := range bindings {
		switch v.(type) {
		case func() bool, func() string, func() int, func() float64:
			getters[name] = true
		}
	}
	if len(getters) == 0 {
		return
	}
	rewrite := func(e *ast.Expr) {
		id, ok := (*e).(*ast.Ident)
		if ok && id.Obj == nil && getters[id.Name] {
			*e = &ast.CallExpr{Fun: id, Lparen: id.End(), Rparen: id.End()}
		}
	}
	list := func(exprs []ast.Expr) {
		for i := range exprs {
			rewrite(&exprs[i])
		}
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.CallExpr:
			list(n.Args)
		case *ast.ValueSpec:
			list(n.Values)
		case *ast.AssignStmt:
			list(n.Rhs)
		case *ast.BinaryExpr:
			rewrite(&n.X)
			rewrite(&n.Y)
		case *ast.UnaryExpr:
			rewrite(&n.X)
		case *ast.ParenExpr:
			rewrite(&n.X)
		case *ast.IfStmt:
			rewrite(&n.Cond)
		case *ast.ForStmt:
			rewrite(&n.Cond)
		case *ast.SwitchStmt:
			rewrite(&n.Tag)
		case *ast.CaseClause:
			list(n.List)
		case *ast.IndexExpr:
			rewrite(&n.Index)
		case *ast.RangeStmt:
			rewrite(&n.X)
		case *ast.ReturnStmt:
			list(n.Results)
		case *ast.CompositeLit:
			list(n.Elts)
		}
		return true
	})
}
