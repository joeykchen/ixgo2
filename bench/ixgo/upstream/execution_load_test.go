package upstream

import (
	"fmt"
	"go/ast"
	"go/token"
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayExecutionLoad(t *testing.T) {
	loop := fixtureBlock(t, "frame_calls_bench_test.go", "BenchmarkExecutionDescriptionLoad").List[0].(*ast.RangeStmt)
	// Preserve the composite literal and the entire generation loop.
	counts := []int{8, 1100}
	if len(loop.X.(*ast.CompositeLit).Elts) != len(counts) {
		t.Fatal("changed load sizes")
	}
	size := &ast.IndexExpr{X: loop.X, Index: ast.NewIdent("index")}
	init := &ast.AssignStmt{Lhs: []ast.Expr{loop.Value}, Tok: token.DEFINE, Rhs: []ast.Expr{size}}
	generate := sourceGenerator(t, append([]ast.Stmt{init}, loop.Body.List[:4]...), "index int", "source")
	for idx, count := range counts {
		src := generate(idx)
		for _, mode := range []ixgo.Mode{0, ixgo.ExperimentalSupportGC, ixgo.ExperimentalSupportGC | ixgo.EnableGCExecutionPlan} {
			t.Run(fmt.Sprintf("%d/%d", count, mode), func(t *testing.T) {
				ref := loadContext(t, ixgo.NewContext(ixgo.DisableMemo|mode), src)
				f := bindPointerCheck(t, "load_bench.go", src, `
func Check(n int)(int,int,bool){
 a:=work(n)
 b:=work(n+1)
 return *a,*b,a!=b
}
`)
				// Keep the first result alive across the second call's collections.
				work := func(n int) *int {
					t.Helper()
					ptr, err := ref.RunFunc("work", n)
					if err != nil {
						t.Fatal(err)
					}
					return ptr.(*int)
				}
				a, b := work(-5), work(-4)
				sum := count * (count - 1) / 2
				if a == b || *a != sum-5 || *b != sum-4 {
					t.Fatal("reference pointers", a, b, *a, *b)
				}
				want := []any{*a, *b, true}
				for _, budget := range []int{limit, 1} {
					got, err := invoke(f, budget, x.Int(-5))
					if err != nil || !reflect.DeepEqual(got.Interface(), want) {
						t.Fatal(got, err, want)
					}
				}
			})
		}
	}
}
