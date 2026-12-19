package main

import (
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"strings"

	"github.com/joeykchen/ixgo2/xgofront"
)

// The previous Go declarations provide type context. Only the new input
// and its imports are evaluated, so earlier initializers never run twice.
func (r *session) eval(src string) (token.Token, []any, error) {
	if !r.xgo {
		return r.Eval(src)
	}
	scan := inputScanner([]byte(src), 0)
	_, tok, _ := scan.Scan()
	_, next, id := scan.Scan()
	// A blank function is legal alongside every user declaration.
	name, code := "_", "func _(){\n"+src+"\n}\n"
	switch tok {
	case token.IMPORT, token.TYPE, token.EOF:
		return r.Eval(src)
	case token.FUNC:
		if next != token.IDENT {
			return r.Eval(src)
		}
		name, code = id, src+"\n"
	}
	tree, err := (xgofront.Config{}).AST(map[string][]byte{"input.xgo": []byte(r.Source() + "\n" + code)})
	if err != nil {
		return tok, nil, err
	}
	for i := len(tree.File.Decls) - 1; i >= 0; i-- {
		f, ok := tree.File.Decls[i].(*ast.FuncDecl)
		if !ok || f.Recv != nil || f.Name.Name != name {
			continue
		}
		f.Doc = nil
		var node any = f
		if tok != token.FUNC {
			// XGo drops constant expression statements. Let the REPL evaluate
			// the original constant, including values wider than a machine int.
			switch {
			case len(f.Body.List) == 0:
				return r.Eval(src)
			case tok == token.IDENT && next != token.PERIOD && r.outputCall(f.Body.List):
				node = f.Body
			default:
				node = f.Body.List
			}
		}
		var text strings.Builder
		if err := format.Node(&text, token.NewFileSet(), node); err != nil {
			return tok, nil, err
		}
		return r.EvalWithImports(text.String(), tree.File.Imports...)
	}
	return tok, nil, fmt.Errorf("missing XGo input")
}

// Only suppress the byte count and error for implicit output commands.
// A script may declare a function named print or explicitly call fmt.Print.
func (r *session) outputCall(stmts []ast.Stmt) bool {
	if len(stmts) != 1 {
		return false
	}
	expr, ok := stmts[0].(*ast.ExprStmt)
	if !ok {
		return false
	}
	call, ok := expr.X.(*ast.CallExpr)
	if !ok {
		return false
	}
	fn, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := fn.X.(*ast.Ident)
	return ok && r.bindings[pkg.Name+"."+fn.Sel.Name] != nil
}
