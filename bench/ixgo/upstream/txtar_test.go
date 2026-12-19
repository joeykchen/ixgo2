package upstream

import (
	"bytes"
	"go/ast"
	"go/types"
	"slices"
	"strconv"
	"strings"
	"testing"

	ref "github.com/goplus/ixgo/fsys/txtar"
	"github.com/joeykchen/ixgo2/fsys/txtar"
)

// The size limit case builds its archive with strings.Repeat.
func archiveInput(t *testing.T, e ast.Expr) string {
	t.Helper()
	if c, ok := e.(*ast.CallExpr); ok {
		if types.ExprString(c.Fun) != "strings.Repeat" || len(c.Args) != 2 {
			t.Fatal(types.ExprString(e))
		}
		n, err := strconv.Atoi(c.Args[1].(*ast.BasicLit).Value)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Repeat(fixtureString(t, c.Args[0]), n)
	}
	return fixtureString(t, e)
}

func TestReplayTxtar(t *testing.T) {
	for _, test := range []struct {
		name  string
		count int
	}{{"TestSplitFiles", 16}, {"TestSplitGopFiles", 3}} {
		loop := fixtureBlock(t, "fsys/txtar/txtar_test.go", test.name).List[0].(*ast.RangeStmt)
		rows := loop.X.(*ast.CompositeLit).Elts
		if len(rows) != test.count {
			t.Fatalf("%s: %d rows", test.name, len(rows))
		}
		split := loop.Body.List[0].(*ast.AssignStmt).Rhs[0].(*ast.CallExpr)
		prog := fixtureString(t, split.Args[1])
		for _, row := range rows {
			fields := make(map[string]ast.Expr)
			for _, entry := range row.(*ast.CompositeLit).Elts {
				kv := entry.(*ast.KeyValueExpr)
				fields[kv.Key.(*ast.Ident).Name] = kv.Value
			}
			t.Run(test.name+"/"+fixtureString(t, fields["name"]), func(t *testing.T) {
				src := archiveInput(t, fields["in"])
				want, refErr := ref.SplitFiles([]byte(src), prog)
				got, err := txtar.SplitFiles([]byte(src), prog)
				if expected := fields["wantErr"]; expected != nil {
					msg := fixtureString(t, expected)
					if refErr == nil || err == nil || refErr.Error() != msg || err.Error() != msg {
						t.Fatalf("ixgo %v, ixgo2 %v, want %q", refErr, err, msg)
					}
					return
				}
				if err != nil || refErr != nil {
					t.Fatal(err, refErr)
				}
				if got.ProgName != want.ProgName || got.NoHeader != want.NoHeader || !slices.Equal(got.Files, want.Files) {
					t.Fatalf("ixgo2 %+v, ixgo %+v", got, want)
				}
				for _, name := range want.Files {
					if !bytes.Equal(got.Data(name), want.Data(name)) {
						t.Errorf("%q: got %q, want %q", name, got.Data(name), want.Data(name))
					}
				}
			})
		}
	}
}
