package frontend_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplImportedBindings(t *testing.T) {
	h := x.Bindings{
		"example.com/one": x.SourcePackage{"a.go": `package values
 var N=40
 func Add(n int)int{return N+n}
 func Generic[T any](x T)T{return x}
 func private(){}
 `},
		"example.com/two": x.SourcePackage{"b.go": `package values; func Other()int{return 2}`},
	}
	r := compiler.NewRepl(h)
	inspectEval(t, r, `import "example.com/one"`)
	retained := ixgotest.GoFunc(t, ixgotest.Bind(t, r.Instance(), "values.Add")).(func(int) int)
	if retained(2) != 42 {
		t.Fatal("initial value")
	}
	inspectEval(t, r, `var result=values.Add(2)`)
	inspectEval(t, r, "values.N++")
	if v := ixgotest.Invoke(t, r.Instance(), "example.com/one.Add", x.Int(1)); v.Int() != 42 || retained(1) != 42 {
		t.Fatal("stale package", v)
	}
	if _, _, err := r.Eval("var broken=values.Bad"); err == nil {
		t.Fatal("bad input accepted")
	}
	if v := ixgotest.Invoke(t, r.Instance(), "values.Add", x.Int(2)); v.Int() != 43 {
		t.Fatal(v)
	}
	inspectEval(t, r, `import _ "example.com/two"`)
	for _, key := range []string{"values.Add", "values.Other", "example.com/one.Generic", "example.com/one.N", "example.com/one.private"} {
		if _, err := r.Instance().Bind(key); err == nil {
			t.Fatal("unexpected function", key)
		}
	}
	if _, ok := r.Instance().GlobalAddr("example.com/one.N"); ok {
		t.Fatal("exposed global")
	}
	if retained(1) != 42 || ixgotest.Invoke(t, r.Instance(), "example.com/two.Other").Int() != 2 {
		t.Fatal("lost binding")
	}
	for _, p := range []*x.Program{r.Program(), ixgotest.RoundTrip(t, r.Program())} {
		i := ixgotest.New(t, p)
		if v := ixgotest.Invoke(t, i, "example.com/one.Add", x.Int(2)); v.Int() != 42 {
			t.Fatal("new instance", v)
		}
	}
}
