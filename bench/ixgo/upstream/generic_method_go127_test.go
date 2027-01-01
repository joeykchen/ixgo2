//go:build go1.27

package upstream

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/methodset"
)

func TestReplayGenericMethodSet(t *testing.T) {
	body := fixtureBlock(t, "typeparam_method_test.go", "TestIsGenericMethod")
	src := fixtureString(t, body.List[0].(*ast.AssignStmt).Rhs[0])
	src += fixtureString(t, body.List[1].(*ast.IfStmt).Body.List[0].(*ast.AssignStmt).Rhs[0])
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, "methods.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	info := &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}}
	pkg, err := new(types.Config).Check("methods", fs, []*ast.File{f}, info)
	if err != nil {
		t.Fatal(err)
	}
	check := func(s *types.Selection, want bool) {
		var got bool
		allocs := testing.AllocsPerRun(100, func() { got = methodset.Generic(s) })
		if got != want || allocs != 0 {
			t.Errorf("%s generic=%v want %v allocations=%g", s, got, want, allocs)
		}
	}
	for _, s := range info.Selections {
		check(s, false)
	}
	count := 0
	// The fixture's parameters include the concrete instantiation.
	sig := pkg.Scope().Lookup("selections").(*types.Func).Signature()
	for param := range sig.Params().Variables() {
		typ := param.Type()
		for _, recv := range []types.Type{typ, types.NewPointer(typ)} {
			set := types.NewMethodSet(recv)
			for i := range set.Len() {
				sel := set.At(i)
				name := sel.Obj().Name()
				generic := name == "Method" || name == "PointerMethod"
				check(sel, generic)
				if _, ok := methodset.Lookup(recv, name); ok == generic {
					t.Errorf("incorrect runtime lookup for %s", sel)
				}
				count++
			}
		}
	}
	if count != 26 || len(info.Selections) != 16 {
		t.Fatalf("method set entries %d, selectors %d", count, len(info.Selections))
	}
	// Exercise both method values and expressions in a separate source file.
	const probe = `package methods
    func Run() int {
        var b Base
        o, p, g := Outer{}, PointerOuter{&b}, Generic[int]{}
        selections(b, o, p, g)
        o.Value()
        (*Outer).Pointer(&o)
        p.Value()
        PointerOuter.Pointer(p)
        g.Pointer()
        fv := o.Method[int]
        fp := (*Generic[int]).PointerMethod[int]
        return g.Value() + fv(1) + p.PointerMethod(2) + fp(&g, 4) +
            g.Method(8) + Base.Method(b, 16) + (*Base).PointerMethod(&b, 32)
    }`
	p, err := compiler.CompileFiles(map[string]string{"methods.go": src, "calls.go": probe}, nil)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	fn, err := i.Bind("Run")
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		v, e := invoke(fn, budget)
		if e != nil || v.Interface() != 63 {
			t.Fatalf("budget %d got %v, %v", budget, v.Interface(), e)
		}
	}
}
