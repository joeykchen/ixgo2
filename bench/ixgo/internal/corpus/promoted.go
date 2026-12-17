package corpus

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/types"
	"strings"
)

// Recover the format from the original helper. Only accept its complete
// operand list and simple placeholders, never arbitrary widths or indices.
func sourcePattern(info *types.Info, body *ast.BlockStmt, params ...string) string {
next:
	for node := range ast.Preorder(body) {
		e, ok := node.(ast.Expr)
		if !ok {
			continue
		}
		call := method(e, "Sprintf")
		if call == nil || !isIdent(call.Fun.(*ast.SelectorExpr).X, "fmt") || len(call.Args) != len(params)+1 {
			continue
		}
		for i, arg := range call.Args[1:] {
			if !isIdent(arg, params[i]) {
				continue next
			}
		}
		format := literal(info, call.Args[0])
		if strings.Count(format, "%") == len(params) && !strings.Contains(strings.NewReplacer("%q", "", "%s", "", "%d", "").Replace(format), "%") {
			return format
		}
	}
	return ""
}

// Index generated sources separately from the complete literal programs
// in the same tests, retaining every call site when layouts repeat.
func (s *scanner) promotedTemplates(name string, f *ast.File, info *types.Info) {
	var layout string
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil && fn.Name.Name == "promotedWrapperSrc" {
			layout = sourcePattern(info, fn.Body, "fields", "prefix", "mode", "prefix", "mode", "mode")
		}
	}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		loader, format := "promotedWrapperSrc", layout
		if fn.Name.Name == "TestInterpretedPromotedMethodSharing" {
			loader, format = "load", sourcePattern(info, fn.Body, "prefix")
		} else if !strings.HasPrefix(fn.Name.Name, "TestPromotedMethodLayout") {
			continue
		}
		if format == "" {
			continue
		}
		for n := range ast.Preorder(fn.Body) {
			call, ok := n.(*ast.CallExpr)
			if !ok || !isIdent(call.Fun, loader) {
				continue
			}
			var src string
			switch {
			case loader == "load" && len(call.Args) == 1:
				prefix := literal(info, call.Args[0])
				if prefix == "" {
					continue
				}
				src = fmt.Sprintf(format, prefix)
			case loader == "promotedWrapperSrc" && len(call.Args) == 3:
				args := bindings(nil).strings(info, call.Args[:2])
				v := info.Types[call.Args[2]].Value
				if args == nil || v == nil || v.Kind() != constant.Int {
					continue
				}
				mode, ok := constant.Int64Val(v)
				if !ok {
					continue
				}
				src = fmt.Sprintf(format, args[0], args[1], mode, args[1], mode, mode)
			default:
				continue
			}
			if out := s.add(src, Location{name, fn.Name.Name + "/generated", s.line(call)}); out != nil {
				out.Template = true
			}
		}
	}
}
