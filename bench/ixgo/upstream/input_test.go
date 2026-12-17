package upstream

import (
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
)

func fixtureFile(t testing.TB, file string) *ast.File {
	t.Helper()
	root := os.Getenv("IXGO_TEST_ROOT")
	if root == "" {
		t.Skip("set IXGO_TEST_ROOT for live test input")
	}
	f, e := parser.ParseFile(token.NewFileSet(), filepath.Join(root, file), nil, parser.SkipObjectResolution)
	if e != nil {
		t.Fatal(e)
	}
	return f
}

func fixtureBlock(t testing.TB, file, fn string) *ast.BlockStmt {
	t.Helper()
	for _, d := range fixtureFile(t, file).Decls {
		if decl, ok := d.(*ast.FuncDecl); ok && decl.Name.Name == fn {
			return decl.Body
		}
	}
	t.Fatalf("missing %s in %s", fn, file)
	return nil
}

func fixtureString(t testing.TB, e ast.Expr) string {
	t.Helper()
	s, err := strconv.Unquote(e.(*ast.BasicLit).Value)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Run only the source-building statements from a trusted upstream test in
// the reference interpreter. Feed the resulting bytes to both compilers.
// This keeps the declaration formats, operator tables and loop bounds in
// the original test, including builders that cannot run natively on Wasm.
func sourceGenerator(t testing.TB, statements []ast.Stmt, params, output string, imports ...string) func(...any) string {
	t.Helper()
	return generateString(t, statements, params, output+".String()", imports...)
}

func generateString(t testing.TB, statements []ast.Stmt, params, result string, imports ...string) func(...any) string {
	t.Helper()
	var code strings.Builder
	code.WriteString("package main\nimport(\"fmt\";\"strings\"")
	for _, pkg := range imports {
		fmt.Fprintf(&code, ";%q", pkg)
	}
	fmt.Fprintf(&code, ")\nfunc Generate(%s) string{\n", params)
	if err := format.Node(&code, token.NewFileSet(), statements); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(&code, "\nreturn %s\n}", result)
	ref := loadContext(t, ixgo.NewContext(ixgo.DisableMemo), code.String())
	return func(args ...any) string {
		t.Helper()
		v, err := ref.RunFunc("Generate", args...)
		if err != nil {
			t.Fatal(err)
		}
		return v.(string)
	}
}
