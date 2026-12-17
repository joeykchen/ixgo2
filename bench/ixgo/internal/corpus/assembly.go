package corpus

import (
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
	"strings"
)

// Only attach complete strings consumed by an actual loader. Unsupported
// expressions leave the original fragment and its rejection intact.
func (s *scanner) assembly(body *ast.BlockStmt, info *types.Info) {
	for n := range ast.Preorder(body) {
		switch x := n.(type) {
		case *ast.BlockStmt:
			if len(x.List) < 3 {
				continue
			}
			id, rhs := assignment(x.List[0], token.DEFINE)
			r, ok := bindings(nil).eval(info, rhs).(replacement)
			if !ok || id == "" || len(r.call.Args) != 4 {
				continue
			}
			raw := literal(info, r.call.Args[2])
			i, ok := s.index[raw]
			if !ok {
				continue
			}
			if src := assemble(info, x.List[1:], id, r.src, "", 0); src != "" {
				s.Scripts[i].Assembly = []Instance{{"assembled", src}}
				return
			}
		case *ast.RangeStmt:
			values, ok := x.X.(*ast.CompositeLit)
			n, hasName := x.Value.(*ast.Ident)
			if !ok || !hasName || x.Tok != token.DEFINE || !isIdent(x.Key, "_") || len(x.Body.List) < 2 {
				continue
			}
			t, ok := values.Type.(*ast.ArrayType)
			if !ok || t.Len != nil || !isIdent(t.Elt, "int") {
				continue
			}
			id, rhs := assignment(x.Body.List[0], token.DEFINE)
			raw := literal(info, rhs)
			i, ok := s.index[raw]
			if id == "" || !ok {
				continue
			}
			var all []Instance
			remaining := 4096
			for _, v := range values.Elts {
				count, ok := v.(*ast.BasicLit)
				if !ok || count.Kind != token.INT {
					return
				}
				num, err := strconv.ParseInt(count.Value, 0, 32)
				if err != nil || int(num) >= remaining {
					return
				}
				remaining -= int(num) + 1
				src := assemble(info, x.Body.List[1:], id, raw, n.Name, int(num))
				if src == "" {
					return
				}
				all = append(all, Instance{n.Name + "=" + strconv.Itoa(int(num)), src})
			}
			s.Scripts[i].Assembly = all
			return
		}
	}
}

func assignment(stmt ast.Stmt, op token.Token) (string, ast.Expr) {
	a, ok := stmt.(*ast.AssignStmt)
	if !ok || a.Tok != op || len(a.Lhs) != 1 || len(a.Rhs) != 1 {
		return "", nil
	}
	if id, ok := a.Lhs[0].(*ast.Ident); ok {
		return id.Name, a.Rhs[0]
	}
	return "", nil
}

func assemble(info *types.Info, stmts []ast.Stmt, id, header, bound string, count int) string {
	var out strings.Builder
	out.WriteString(header)
	for _, stmt := range stmts {
		if name, expr := assignment(stmt, token.ADD_ASSIGN); name == id {
			s := literal(info, expr)
			if s == "" {
				return ""
			}
			out.WriteString(s)
			continue
		}
		if loop, ok := stmt.(*ast.ForStmt); ok {
			pattern := repeatPattern(info, loop, id, bound)
			if pattern == "" {
				return ""
			}
			prefix, suffix, _ := strings.Cut(pattern, "%d")
			for i := range count {
				out.WriteString(prefix)
				out.WriteString(strconv.Itoa(i))
				out.WriteString(suffix)
			}
			continue
		}
		if consumes(stmt, id) {
			return out.String()
		}
		return ""
	}
	return ""
}

// The benchmark passes its source inside b.Run's b.Loop. Do not search
// arbitrary branches or unused callbacks for an apparent load.
func consumes(stmt ast.Stmt, id string) bool {
	if e, ok := stmt.(*ast.ExprStmt); ok {
		run := method(e.X, "Run")
		if run == nil || len(run.Args) != 2 {
			return false
		}
		fn, ok := run.Args[1].(*ast.FuncLit)
		if !ok || len(fn.Body.List) != 2 {
			return false
		}
		report, ok := fn.Body.List[0].(*ast.ExprStmt)
		loop, isLoop := fn.Body.List[1].(*ast.ForStmt)
		if !ok || method(report.X, "ReportAllocs") == nil || !isLoop || loop.Init != nil ||
			loop.Post != nil || method(loop.Cond, "Loop") == nil || len(loop.Body.List) == 0 {
			return false
		}
		stmt = loop.Body.List[0]
	}
	a, ok := stmt.(*ast.AssignStmt)
	if !ok || len(a.Rhs) != 1 {
		return false
	}
	if call := method(a.Rhs[0], "LoadInterp"); call != nil {
		return len(call.Args) == 2 && isIdent(call.Args[1], id)
	}
	call, ok := a.Rhs[0].(*ast.CallExpr)
	return ok && isIdent(call.Fun, "loadTestCompiler") && len(call.Args) == 3 && isIdent(call.Args[2], id)
}

// Accept only for i:=0; i<count; i++ { src += fmt.Sprintf("...%d...",i) }.
// Substitution is bounded and does not execute arbitrary user format strings.
func repeatPattern(info *types.Info, loop *ast.ForStmt, id, bound string) string {
	i, init := assignment(loop.Init, token.DEFINE)
	zero, ok := init.(*ast.BasicLit)
	test, okTest := loop.Cond.(*ast.BinaryExpr)
	post, okPost := loop.Post.(*ast.IncDecStmt)
	if bound == "" || !ok || zero.Value != "0" || i == bound || i == id ||
		!okTest || test.Op != token.LSS || !isIdent(test.X, i) || !isIdent(test.Y, bound) ||
		!okPost || post.Tok != token.INC || !isIdent(post.X, i) || len(loop.Body.List) != 1 {
		return ""
	}
	name, expr := assignment(loop.Body.List[0], token.ADD_ASSIGN)
	call := method(expr, "Sprintf")
	if name != id || call == nil || !isIdent(call.Fun.(*ast.SelectorExpr).X, "fmt") || len(call.Args) != 2 || !isIdent(call.Args[1], i) {
		return ""
	}
	s := literal(info, call.Args[0])
	if strings.Count(s, "%") != 1 || !strings.Contains(s, "%d") {
		return ""
	}
	return s
}
