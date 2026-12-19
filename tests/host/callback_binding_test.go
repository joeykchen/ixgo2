package host_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestCallbackBindingRoutes(t *testing.T) {
	apply := ixgo2.HostFunc[func(func() int) int](func(f ixgo2.CallFrame) {
		f.SetInt(0, f.Callback(0)()[0].Int()+1)
	})
	for _, decl := range []string{"", "func apply(func() int) int;", "func apply(func() int) int {return 0};"} {
		src := "package main;" + decl + "func run() int { return apply(func() int {return 41}) }"
		b := ixgo2.Bindings{"apply": apply}
		p, err := compiler.Compile("test.go", src, b)
		if err != nil {
			t.Fatal(decl, err)
		}
		image, err := ixgo2.MarshalBytecode(p)
		if err != nil {
			t.Fatal(err)
		}
		b["apply"] = func(cb func() int) int { return cb() + 2 }
		q, err := (ixgo2.LoadOptions{}).LoadBytecode(image, b)
		if err != nil {
			t.Fatal(err)
		}
		for prog, want := range map[*ixgo2.Program]int{p: 42, q: 43} {
			if got := ixgotest.Run(t, prog, "run").Int(); got != want {
				t.Fatalf("%s: got %d, want %d", decl, got, want)
			}
		}
		bad := apply
		bad.Effect = ixgo2.EffectPure
		b["apply"] = bad
		if _, err := compiler.Compile("test.go", src, b); err == nil || !strings.Contains(err.Error(), "apply: callbacks require EffectUnknown") {
			t.Fatalf("%s: %v", decl, err)
		}
		if _, err := (ixgo2.LoadOptions{}).LoadBytecode(image, b); err == nil {
			t.Fatal("accepted invalid effect")
		}
	}
}

func TestHostResultSurvivesReentry(t *testing.T) {
	b := ixgo2.Bindings{
		"pair": ixgo2.HostFunc[func(func() (int, int)) (int, int)](func(f ixgo2.CallFrame) {
			f.SetInt(0, 40)
			next := f.Callback(0)
			next()
			f.SetInt(1, next()[1].Int())
		}),
	}
	p := ixgotest.Compile(t, `func run() int {
		n := 0
		a,b := pair(func()(int,int){ n++; return -1,n })
		return a+b
	}`, b)
	q, err := (ixgo2.LoadOptions{}).LoadBytecode(ixgotest.Marshal(t, p), b)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*ixgo2.Program{p, q} {
		fn := ixgotest.Func(t, prog, "run")
		fn.Budget = 1
		v, err := fn.Call()
		for n := 0; n < 200 && err == ixgo2.ErrBudget; n++ {
			v, err = fn.Resume()
		}
		if err != nil || v.Int() != 42 {
			t.Errorf("got %v, %v", v, err)
		}
	}
}
