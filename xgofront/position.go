package xgofront

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"
)

// Location reports a node's position. Generated nodes often have no token
// positions, so resolve the enclosing statement's line directive on demand.
func (s *Source) Location(node, enclosing ast.Node) string {
	if pos := s.Fset.Position(node.Pos()); pos.IsValid() {
		return pos.String()
	}
	return s.directive(enclosing)
}

func (s *Source) directive(node ast.Node) string {
	var comments *ast.CommentGroup
	switch n := node.(type) {
	case ast.Stmt:
		comments = s.comments[n]
	case *ast.FuncDecl:
		comments = n.Doc
	case *ast.GenDecl:
		comments = n.Doc
	}
	if comments != nil {
		for _, c := range comments.List {
			if location, ok := strings.CutPrefix(strings.TrimSpace(c.Text), "//line "); ok {
				return location
			}
		}
	}
	return "-"
}

// Reserve one offset per //line directive in the generated file. Offsets
// survive bytecode serialization without retaining or reparsing the source.
func (s *Source) anchorOperations() token.Pos {
	file := s.Fset.AddFile("generated.go", -1, 1+len(s.comments)+len(s.File.Decls))
	stack := []token.Pos{token.NoPos}
	offset := 0
	ast.Inspect(s.File, func(node ast.Node) bool {
		if node == nil {
			stack = stack[:len(stack)-1]
			return false
		}
		pos := stack[len(stack)-1]
		if _, stmt := node.(ast.Stmt); stmt || len(stack) == 2 {
			if path, line, col := splitLocation(s.directive(node)); line > 0 {
				offset++
				file.AddLineColumnInfo(offset, path, line, col)
				pos = file.Pos(offset)
			}
		}
		stack = append(stack, pos)
		if pos.IsValid() {
			anchorOperation(node, pos)
		}
		return true
	})
	return file.Pos(0)
}

// Only fill mandatory operator tokens. Generated identifiers can be shared,
// and the presence of optional tokens such as Ellipsis changes semantics.
func anchorOperation(node ast.Node, pos token.Pos) {
	operationTokens(node, func(dst *token.Pos) {
		if !dst.IsValid() {
			*dst = pos
		}
	})
}

func operationTokens(node ast.Node, visit func(*token.Pos)) {
	var dst *token.Pos
	switch n := node.(type) {
	case *ast.CallExpr:
		dst = &n.Lparen
	case *ast.BinaryExpr:
		dst = &n.OpPos
	case *ast.UnaryExpr:
		dst = &n.OpPos
	case *ast.StarExpr:
		dst = &n.Star
	case *ast.IndexExpr:
		dst = &n.Lbrack
	case *ast.IndexListExpr:
		dst = &n.Lbrack
	case *ast.CompositeLit:
		dst = &n.Lbrace
	case *ast.KeyValueExpr:
		dst = &n.Colon
	case *ast.SliceExpr:
		dst = &n.Lbrack
	case *ast.TypeAssertExpr:
		dst = &n.Lparen
	case *ast.AssignStmt:
		dst = &n.TokPos
	case *ast.IncDecStmt:
		dst = &n.TokPos
	case *ast.SendStmt:
		dst = &n.Arrow
	case *ast.ForStmt:
		dst = &n.For
	case *ast.RangeStmt:
		dst = &n.For
		visit(&n.Range)
	case *ast.IfStmt:
		dst = &n.If
	case *ast.SwitchStmt:
		dst = &n.Switch
	case *ast.TypeSwitchStmt:
		dst = &n.Switch
	case *ast.SelectStmt:
		dst = &n.Select
	case *ast.CaseClause:
		dst = &n.Case
	case *ast.CommClause:
		dst = &n.Case
	case *ast.BranchStmt:
		dst = &n.TokPos
	case *ast.ReturnStmt:
		dst = &n.Return
	case *ast.GoStmt:
		dst = &n.Go
	case *ast.DeferStmt:
		dst = &n.Defer
	}
	if dst != nil {
		visit(dst)
	}
}

// The Go printer uses statement positions to place line directives. Hide
// synthetic tokens while rendering, then restore the same mutable tree.
func (s *Source) hideAnchors() func() {
	type anchor struct {
		slot *token.Pos
		pos  token.Pos
	}
	var saved []anchor
	file := s.Fset.File(s.File.Package)
	save := func(slot *token.Pos) {
		if file != nil && slot.IsValid() && s.Fset.File(*slot) == file {
			saved = append(saved, anchor{slot, *slot})
			*slot = token.NoPos
		}
	}
	ast.Inspect(s.File, func(node ast.Node) bool {
		operationTokens(node, save)
		return true
	})
	return func() {
		for _, a := range saved {
			*a.slot = a.pos
		}
	}
}

// A directive may omit the column, and the path may contain colons.
func splitLocation(loc string) (path string, line, column int) {
	i := strings.LastIndexByte(loc, ':')
	if i <= 0 {
		return "", 0, 0
	}
	end, err := strconv.Atoi(loc[i+1:])
	if err != nil || end < 1 {
		return "", 0, 0
	}
	if j := strings.LastIndexByte(loc[:i], ':'); j > 0 {
		if n, err := strconv.Atoi(loc[j+1 : i]); err == nil {
			return loc[:j], n, end
		}
	}
	return loc[:i], end, 0
}
