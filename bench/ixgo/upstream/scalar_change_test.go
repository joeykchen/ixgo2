package upstream

import (
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"go/types"
	"strings"
	"testing"
)

// Reuse the local type declarations and boundary values from the instruction
// test. Exercise public conversions with both a value and a typed Go zero.
// The private register binding and nil-slot representation are not observable.
func TestReplayScalarChangeType(t *testing.T) {
	body := fixtureBlock(t, "instruction_test.go", "TestInstructionScalarChangeType")
	var src strings.Builder
	src.WriteString("package main\n")
	var names []string
	for _, stmt := range body.List {
		if decl, ok := stmt.(*ast.DeclStmt); ok {
			if err := format.Node(&src, token.NewFileSet(), decl); err != nil {
				t.Fatal(err)
			}
			src.WriteByte('\n')
			continue
		}
		rows := stmt.(*ast.AssignStmt).Rhs[0].(*ast.CompositeLit).Elts
		for _, row := range rows {
			cols := row.(*ast.CompositeLit).Elts
			if len(cols) != 3 {
				t.Fatal("expected basic, named and other values")
			}
			for _, input := range cols[:2] {
				for _, target := range cols {
					names = append(names, writeScalarChange(&src, input, target))
				}
			}
		}
		break
	}
	if len(names) != 102 {
		t.Fatalf("got %d conversions, want 17 × 2 × 3", len(names))
	}
	checkMatrix(t, map[string]string{"scalars.go": src.String()}, names, 2)
}

func writeScalarChange(src *strings.Builder, input, target ast.Expr) string {
	from := types.ExprString(input.(*ast.CallExpr).Fun)
	to := types.ExprString(target.(*ast.CallExpr).Fun)
	name := "Convert_" + from + "_" + to
	fmt.Fprintf(src, `func %s()(any,any){
 v:=%s; var z %s; var zero %s
 got,empty:=%s(v),%s(z)
 if got!=%s || empty!=zero{panic(%q)}
 return got,empty
}
`, name, types.ExprString(input), from, to, to, to, types.ExprString(target), name)
	return name
}
