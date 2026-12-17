package upstream

import (
	"go/ast"
	"go/types"
	"reflect"
	"strconv"
	"testing"
)

// Run the upstream test's complete builder, including its typed and untyped
// nil branches. Verify both interpreters against native interface values.
func TestReplayLargeVariadicInitializer(t *testing.T) {
	sizes := []int{0, 1, 216, 224, 238, 239, 512, 1024}
	outer := fixtureSizes(t, "interp_test.go", "TestLargeVariadicInitializer", sizes)
	run := outer.Body.List[0].(*ast.ExprStmt).X.(*ast.CallExpr)
	body := run.Args[1].(*ast.FuncLit).Body.List
	generate := sourceGenerator(t, body[:5], types.ExprString(outer.Value)+" int", "source", "strconv")
	for _, n := range sizes {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			var want []any
			for j := range n {
				want = append(want, [5]any{j, strconv.Itoa(j), j%2 == 0, nil, (*int)(nil)}[j%5])
			}
			compareCalls(t, generate(n), "", func(p instructionPair) {
				ref := p.run("Values")
				got := p.call("Values").Anys()
				if !reflect.DeepEqual(ref, want) || !reflect.DeepEqual(got, want) {
					t.Fatalf("budget=%d: ixgo=%#v ixgo2=%#v want %#v", p.budget, ref, got, want)
				}
			})
		})
	}
}
