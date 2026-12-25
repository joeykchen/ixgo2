package frontend_test

import (
	"bytes"
	"go/constant"
	"go/token"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestQualifiedSourceSymbols(t *testing.T) {
	const root = `package sample
 import alias "example.com/trans"
 const Value=alias.C
 func Read() int{return alias.Counter}
 `
	h := x.Bindings{
		"example.com/trans": x.SourcePackage{"src.go": `package dep; import _ "example.com/shared/v2"; const C = 40;var Counter=7;func Add(n int)int{return Counter+n}`},
		"example.com/shared/v2": x.SourcePackage{"src.go": `package shared
 const private=2
 type T int
 func(v T) Add(n int) int{return int(v)+n}
 func Identity[A any](a A)A{return a}
 `},
		"example.com/unused": x.SourcePackage{"src.go": `package unused;const X=1`},
	}
	p, err := (compiler.Options{ExposeMethods: true}).CompileFiles(map[string]string{"main.go": root}, h)
	if err != nil {
		t.Fatal(err)
	}
	i := ixgotest.New(t, p)
	for _, k := range []string{"Value", "sample.Value", "dep.C", "example.com/trans.C", "shared.private", "example.com/shared/v2.private"} {
		s, ok := p.GetSymbol(k)
		c, found := p.Const(k)
		if !ok || s.Kind != token.CONST || !found || constant.Val(c) == nil {
			t.Fatal(k, s, c)
		}
	}
	for _, k := range []string{"alias.C", "extra.dep.C", "example.com/unused.X", "unused.X", "private", ".Value", "shared.Missing"} {
		if s, ok := p.GetSymbol(k); ok {
			t.Fatal(k, s)
		}
	}
	if s, ok := p.GetSymbol("shared.Identity"); !ok || s.Kind != token.FUNC {
		t.Fatal(s)
	}
	if _, err := i.Bind("shared.Identity"); err == nil {
		t.Fatal("uninstantiated template bound")
	}
	q, err := i.Named("shared.T", x.Int(40))
	if err != nil {
		t.Fatal(err)
	}
	m, err := i.BindMethod(q.Interface(), "Add")
	if err != nil {
		t.Fatal(err)
	}
	if n := ixgotest.Call(t, m.Func(), x.Int(2)).Int(); n != 42 {
		t.Fatal(n)
	}
	if err := i.SetGlobal("dep.Counter", x.Int(40)); err != nil {
		t.Fatal(err)
	}
	if n, ok := i.Global("example.com/trans.Counter"); !ok || n.Int() != 40 {
		t.Fatal(n)
	}
	if n := ixgotest.Invoke(t, i, "sample.Read").Int(); n != 40 {
		t.Fatal(n)
	}
	if n := ixgotest.Invoke(t, i, "example.com/trans.Add", x.Int(2)).Int(); n != 42 {
		t.Fatal(n)
	}
	if n, _ := ixgotest.New(t, p).Global("dep.Counter"); n.Int() != 7 {
		t.Fatal(n)
	}
	unexposed, err := compiler.Compile("sample.go", root, h)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := unexposed.GetSymbol("dep.C"); ok {
		t.Fatal("leaked symbol data")
	}
	j := ixgotest.New(t, unexposed)
	if _, err := j.Bind("dep.Add"); err == nil {
		t.Fatal("imported function exposed without opt-in")
	}
	if _, ok := j.Global("dep.Counter"); ok {
		t.Fatal("imported global exposed without opt-in")
	}
}

func TestQualifiedAmbiguity(t *testing.T) {
	h := x.Bindings{"a.io/1": x.SourcePackage{"a.go": "package shared;const A=1;var C int;type T int;func F(){}"}, "a.io/2": x.SourcePackage{"a.go": "package shared; const B=2"}}
	p, err := (compiler.Options{ExposeMethods: true}).CompileFiles(map[string]string{"a.go": `package main; import(_ "a.io/1";_ "a.io/2")`}, h)
	if err != nil {
		t.Fatal(err)
	}
	i := ixgotest.New(t, p)
	for _, key := range []string{"A", "C", "T", "F"} {
		if _, ok := p.GetSymbol("shared." + key); ok {
			t.Fatal(key)
		}
		if _, ok := p.GetSymbol("a.io/1." + key); !ok {
			t.Fatal(key)
		}
	}
	if _, ok := p.Type("shared.T"); ok {
		t.Fatal("ambiguous type")
	}
	if _, ok := p.Const("shared.A"); ok {
		t.Fatal("ambiguous const")
	}
	if _, err := i.Bind("shared.F"); err == nil {
		t.Fatal("ambiguous function")
	}
	if _, ok := i.Global("shared.C"); ok {
		t.Fatal("ambiguous global")
	}
}

// Publishing receiver types allocates both descriptor and wrapper IDs.
// Each fresh compile must produce the same image, even with multiple imports.
func TestQualifiedImageOrder(t *testing.T) {
	const src = `package z; import (_ "z"; _ "b"; _ "a"); const Value=1`
	h := x.Bindings{}
	for _, name := range []string{"z", "a", "b"} {
		h[name] = x.SourcePackage{"dep.go": "package " + name + "; const Value=2; type T int; func (n T) Read()int{return int(n)}"}
	}
	opt := compiler.Options{ExposeMethods: true}
	compile := func() *x.Program {
		p, err := opt.CompileFiles(map[string]string{"main.go": src}, h)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := compile()
	first := ixgotest.Marshal(t, p)
	for range 16 {
		if !bytes.Equal(first, ixgotest.Marshal(t, compile())) {
			t.Fatal("unstable symbol image")
		}
	}
	// The import path "z" shadows the root's optional package qualifier.
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		for key, want := range map[string]string{"Value": "1", "z.Value": "2"} {
			if v, ok := prog.Const(key); !ok || v.String() != want {
				t.Errorf("%s = %v, want %s", key, v, want)
			}
		}
	}
}
