package gofront

import (
	"go/ast"
	"go/token"
	"go/types"
)

// ConstantArrayLen uses the declaration's evaluation rules for this instance.
func (s *Instance) ConstantArrayLen(e ast.Expr) bool { return s.view.fixedRanges[e] }

// ConstantArrayLen reports whether range may skip evaluating e when
// the loop only needs indices. Use the types before specialization.
func ConstantArrayLen(info *types.Info, e ast.Expr) bool {
	t := info.TypeOf(e).Underlying()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem().Underlying()
	}
	if _, ok := t.(*types.Array); !ok {
		return false
	}
	constant := true
	ast.Inspect(e, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			if info.Types[x].Value != nil {
				return false
			}
			if !info.Types[x.Fun].IsType() {
				constant = false
			}
		case *ast.UnaryExpr:
			if x.Op == token.ARROW {
				constant = false
			}
		}
		return constant
	})
	return constant
}
