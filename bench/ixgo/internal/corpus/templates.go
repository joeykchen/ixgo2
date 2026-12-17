package corpus

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"strings"
)

func hasTemplates(file, test string) bool {
	switch file {
	case "interp_memo_test.go":
		return strings.HasPrefix(test, "TestInterpreterReceiver")
	case "interp_test.go":
		return strings.HasPrefix(test, "TestBinOp") || strings.HasPrefix(test, "TestUnOp") ||
			test == "TestOpTypeChange3" || test == "TestOpConvert"
	}
	return false
}

// The operator, conversion and receiver tests build files by ranging over local []string literals.
// Only expand the straight-line subset used by those tests. A replacement
// becomes a script at the RunFile or loadMainMemoPair call, never just because it was assigned.
type replacement struct {
	src  string
	call *ast.CallExpr
}

type bindings map[string]any

func (s *scanner) templates(name, owner string, body *ast.BlockStmt, info *types.Info) error {
	remaining := 4096 // bound traversal, including nested ranges
	var visit func(*ast.BlockStmt, bindings) error
	visit = func(block *ast.BlockStmt, env bindings) error {
		for _, stmt := range block.List {
			switch n := stmt.(type) {
			case *ast.BlockStmt:
				if err := visit(n, maps.Clone(env)); err != nil {
					return err
				}
			case *ast.RangeStmt:
				id, ok := n.Value.(*ast.Ident)
				if !ok || n.Tok != token.DEFINE || !isIdent(n.Key, "_") {
					return nil
				}
				values, ok := env.eval(info, n.X).([]string)
				if !ok {
					return nil
				}
				for _, value := range values {
					if remaining == 0 {
						return fmt.Errorf("%s:%d: too many template iterations", name, s.line(n))
					}
					remaining--
					inner := maps.Clone(env)
					inner[id.Name] = value
					if err := visit(n.Body, inner); err != nil {
						return err
					}
				}
			case *ast.DeclStmt:
				if d, ok := n.Decl.(*ast.GenDecl); !ok || d.Tok != token.CONST {
					return nil
				}
			case *ast.AssignStmt:
				if len(n.Rhs) != 1 {
					return nil
				}
				if len(n.Lhs) == 1 && n.Tok == token.DEFINE {
					id, ok := n.Lhs[0].(*ast.Ident)
					if !ok {
						return nil
					}
					env[id.Name] = env.eval(info, n.Rhs[0])
					continue
				}
				if call, ok := n.Rhs[0].(*ast.CallExpr); ok && isIdent(call.Fun, "loadMainMemoPair") {
					s.recordReceiver(info, env, call)
					return nil
				}
				call := method(n.Rhs[0], "RunFile")
				if call == nil || len(call.Args) < 2 {
					return nil
				}
				if out, ok := env.eval(info, call.Args[1]).(replacement); ok {
					if script := s.add(out.src, Location{name, owner, s.line(out.call)}); script != nil {
						script.Template = true
					}
				}
			case *ast.ExprStmt:
				if run := method(n.X, "Run"); run != nil && len(run.Args) == 2 && isIdent(run.Fun.(*ast.SelectorExpr).X, "t") {
					if fn, ok := run.Args[1].(*ast.FuncLit); ok {
						return visit(fn.Body, maps.Clone(env))
					}
				}
				if method(n.X, "Log") == nil {
					return nil
				}
			case *ast.IfStmt: // post-call error checks, never expand either branch
				if n.Else != nil || n.Init != nil || len(n.Body.List) != 1 {
					return nil
				}
				stmt, ok := n.Body.List[0].(*ast.ExprStmt)
				if !ok || method(stmt.X, "Fatal") == nil {
					return nil
				}
				cond, ok := n.Cond.(*ast.BinaryExpr)
				if !ok || cond.Op != token.NEQ || !isIdent(cond.Y, "nil") {
					return nil
				}
			default:
				return nil
			}
		}
		return nil
	}
	return visit(body, bindings{})
}

func method(e ast.Expr, name string) *ast.CallExpr {
	if call, ok := e.(*ast.CallExpr); ok {
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == name {
			return call
		}
	}
	return nil
}

func isIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

func (env bindings) eval(info *types.Info, expr ast.Expr) any {
	if src := literal(info, expr); src != "" {
		return src
	}
	switch n := ast.Unparen(expr).(type) {
	case *ast.Ident:
		return env[n.Name]
	case *ast.BinaryExpr:
		a, aok := env.eval(info, n.X).(string)
		b, bok := env.eval(info, n.Y).(string)
		if n.Op == token.ADD && aok && bok {
			return a + b
		}
	case *ast.CompositeLit:
		t, ok := n.Type.(*ast.ArrayType)
		if !ok || t.Len != nil || !isIdent(t.Elt, "string") {
			return nil
		}
		return env.strings(info, n.Elts)
	case *ast.CallExpr:
		sel, ok := n.Fun.(*ast.SelectorExpr)
		if !ok {
			return nil
		}
		if isIdent(sel.X, "strings") {
			switch sel.Sel.Name {
			case "ReplaceAll":
				if args := env.strings(info, n.Args); len(args) == 3 && args[1] != "" && strings.Contains(args[0], args[1]) {
					return receiverTemplate{args[0], args[1], args[2]}
				}
			case "NewReplacer":
				if args := env.strings(info, n.Args); len(args) > 0 && len(args)%2 == 0 {
					return strings.NewReplacer(args...)
				}
			case "Replace":
				if len(n.Args) != 4 {
					return nil
				}
				args := env.strings(info, n.Args[:3])
				v := info.Types[n.Args[3]].Value
				if len(args) == 3 && v != nil && v.Kind() == constant.Int {
					if count, ok := constant.Int64Val(v); ok && int64(int(count)) == count {
						return replacement{call: n, src: strings.Replace(args[0], args[1], args[2], int(count))}
					}
				}
			}
		} else if sel.Sel.Name == "Replace" && len(n.Args) == 1 {
			r, rok := env.eval(info, sel.X).(*strings.Replacer)
			src, ok := env.eval(info, n.Args[0]).(string)
			if ok && rok {
				return replacement{call: n, src: r.Replace(src)}
			}
		}
	}
	return nil
}

func (env bindings) strings(info *types.Info, exprs []ast.Expr) []string {
	out := make([]string, len(exprs))
	for i, e := range exprs {
		v, ok := env.eval(info, e).(string)
		if !ok {
			return nil
		}
		out[i] = v
	}
	return out
}

type receiverTemplate struct{ raw, pattern, base string }

// A receiver fixture consumes []byte(src), where src is the previously
// evaluated replacement. Only expand originals already indexed by expressions.
func (s *scanner) recordReceiver(info *types.Info, env bindings, call *ast.CallExpr) {
	if len(call.Args) != 2 || !isIdent(call.Args[0], "t") {
		return
	}
	arg, ok := call.Args[1].(*ast.CallExpr)
	if !ok || len(arg.Args) != 1 {
		return
	}
	typ, ok := arg.Fun.(*ast.ArrayType)
	if !ok || typ.Len != nil || !isIdent(typ.Elt, "byte") {
		return
	}
	v, ok := env.eval(info, arg.Args[0]).(receiverTemplate)
	if !ok {
		return
	}
	if i, ok := s.index[v.raw]; ok {
		out := Instance{v.base, strings.ReplaceAll(v.raw, v.pattern, v.base)}
		s.Scripts[i].Receivers = append(s.Scripts[i].Receivers, out)
	}
}
