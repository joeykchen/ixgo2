package upstream

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
)

type panicCase struct{ src, want string }

// TestPanicInfo assembles each Go input dynamically. Read its Go 1.26+
// branch and Sprintf template instead of maintaining a second table.
func panicCases(t *testing.T) []panicCase {
	t.Helper()
	root := os.Getenv("IXGO_TEST_ROOT")
	if root == "" {
		t.Skip("use bench/align.sh to select the ixgo test tree")
	}
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(root, "interp_test.go"), nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	literal := func(e ast.Expr) string {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			t.Fatalf("expected upstream string literal, got %T", e)
		}
		value, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	var table *ast.CompositeLit
	var format string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "TestPanicInfo" {
			continue
		}
		for n := range ast.Preorder(fn.Body) {
			switch x := n.(type) {
			case *ast.CompositeLit:
				if _, ok := x.Type.(*ast.ArrayType); ok && table == nil {
					table = x
				}
			case *ast.CallExpr:
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Sprintf" {
					format = literal(x.Args[0])
				}
			}
		}
	}
	if table == nil || len(table.Elts) < 8 || format == "" {
		t.Fatal("missing TestPanicInfo table or template")
	}
	var cases []panicCase
	for _, entry := range table.Elts {
		row, ok := entry.(*ast.CompositeLit)
		if !ok || len(row.Elts) != 2 {
			t.Fatal("invalid TestPanicInfo entry")
		}
		cases = append(cases, panicCase{fmt.Sprintf(format, literal(row.Elts[0])), literal(row.Elts[1])})
	}
	return cases
}

func TestReplayPanicInfo(t *testing.T) {
	ref := ixgo.NewContext(0)
	for idx, tc := range panicCases(t) {
		t.Run(strconv.Itoa(idx), func(t *testing.T) {
			var want observedDelivery
			want.observeReference(ref, nil)
			code, err := ref.RunFile("main.go", tc.src, nil)
			if code != 2 || err == nil || err.Error() != tc.want || len(want.events) != 1 {
				t.Fatalf("%s: ixgo code=%d error=%v events=%v, want %q", tc.src, code, err, want.events, tc.want)
			}
			want.fault = tc.want
			p, err := compiler.Compile("main.go", tc.src, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, budget := range []int{limit, 1} {
				if got := candidateDelivery(t, p, "main", budget, nil, nil); !reflect.DeepEqual(got, want) {
					t.Fatalf("%s: budget=%d ixgo=%v ixgo2=%v", tc.src, budget, want, got)
				}
			}
		})
	}
}
