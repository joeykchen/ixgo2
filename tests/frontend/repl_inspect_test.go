package frontend_test

import (
	"go/token"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func inspectEval(t *testing.T, r *compiler.Repl, src string) {
	t.Helper()
	if _, _, err := r.Eval(src); err != nil {
		t.Fatal(src, err)
	}
}

func TestReplInspectSymbol(t *testing.T) {
	h := x.Bindings{"Host": func(n int) int { return n + 2 }}
	r := compiler.NewRepl(h)
	missing := func(name string) {
		t.Helper()
		if s, v, ok := r.InspectSymbol(name); s != (x.Symbol{}) || v != nil || ok {
			t.Fatal(name, s, v, ok)
		}
	}
	missing("N")
	inspectEval(t, r, "var N = 2")
	missing("N")
	r.Options.ExposeMethods = true
	inspectEval(t, r, "N += 3")
	s, v, ok := r.InspectSymbol("N")
	if !ok || s.Kind != token.VAR || *v.(*int) != 5 {
		t.Fatal(s, v, ok)
	}
	*v.(*int)++
	inspectEval(t, r, "var M = N")
	inspectEval(t, r, "func Host(n int) int")
	_, ptr, ok := r.InspectSymbol("main.N")
	if ptr != v || !ok {
		t.Fatal("address changed", ptr, v)
	}
	if _, m, ok := r.InspectSymbol("M"); !ok || *m.(*int) != 6 {
		t.Fatal(m, ok)
	}
	s, fn, ok := r.InspectSymbol("Host")
	if !ok || s.Kind != token.FUNC {
		t.Fatal(s, fn, ok)
	}
	if got, err := fn.(*x.Func).Call(x.Int(40)); err != nil || got.Int() != 42 {
		t.Fatal(got, err)
	}
	delete(h, "Host")
	if decl, v, ok := r.InspectSymbol("Host"); decl != s || v != nil || ok {
		t.Fatal(decl, v, ok)
	}
	missing("Missing")
}

func TestReplInspectHiddenAddress(t *testing.T) {
	r := compiler.NewRepl(nil)
	r.Options.ExposeMethods = true
	inspectEval(t, r, `var S="old"`)
	_, v, _ := r.InspectSymbol("S")
	ptr := v.(*string)
	*ptr = "live"
	r.Options.ExposeMethods = false
	inspectEval(t, r, `S+="!"`)
	if *ptr != "live!" {
		t.Fatal(*ptr)
	}
	if _, v, ok := r.InspectSymbol("S"); v != nil || ok {
		t.Fatal(v, ok)
	}
	r.Options.ExposeMethods = true
	inspectEval(t, r, "var T=S")
	if _, v, ok := r.InspectSymbol("S"); !ok || v != ptr {
		t.Fatal(v, ptr, ok)
	}
}

func TestReplInspectGeneric(t *testing.T) {
	r := compiler.NewRepl(nil)
	r.Options.ExposeMethods = true
	inspectEval(t, r, "type Box[T any] struct{Value T}")
	inspectEval(t, r, "type Alias[T any] = Box[T]")
	inspectEval(t, r, "type IntBox = Box[int]")
	inspectEval(t, r, "func Identity[T any](v T)T{return v}")
	for _, name := range []string{"Box", "Alias", "Identity"} {
		if s, v, ok := r.InspectSymbol(name); s.Name != name || v != nil || ok {
			t.Fatal(name, s, v, ok)
		}
	}
	_, v, ok := r.InspectSymbol("IntBox")
	if !ok {
		t.Fatal(v)
	}
	for _, typ := range []x.Type{v.(x.Type), reflect.TypeFor[struct{ V int }]()} {
		if f, ok := x.FieldType(typ, 0); !ok || f != reflect.TypeFor[int]() {
			t.Fatal(f, ok)
		}
		for _, n := range []int{-1, 1} {
			if f, ok := x.FieldType(typ, n); ok || f != nil {
				t.Fatal(f, n)
			}
		}
	}
}
