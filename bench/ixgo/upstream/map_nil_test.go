package upstream

import (
	"go/ast"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// The upstream table stores function bodies without a package clause.
// Use its exact RunFile input and let the script check every map operation.
func TestReplayMapNilInterfaces(t *testing.T) {
	body := fixtureBlock(t, "interp_test.go", "TestMapNilInterfaces")
	cases := body.List[0].(*ast.AssignStmt).Rhs[0].(*ast.CompositeLit)
	if len(cases.Elts) != 9 {
		t.Fatalf("got %d cases, want 9", len(cases.Elts))
	}
	for _, elem := range cases.Elts {
		kv := elem.(*ast.KeyValueExpr)
		name := fixtureString(t, kv.Key)
		src := "package main\n" + fixtureString(t, kv.Value)
		t.Run(name, func(t *testing.T) {
			if code, err := ixgo.NewContext(0).RunFile("main.go", src, nil); code != 0 || err != nil {
				t.Fatal("ixgo", code, err)
			}
			p, err := compiler.Compile("main.go", src, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, prog := range []*ixgo2.Program{p, cachedProgram(t, p)} {
				for _, budget := range []int{limit, 1} {
					if err := runHosted(t, prog, budget, false); err != nil {
						t.Fatal("ixgo2", budget, err)
					}
				}
			}
		})
	}
}
