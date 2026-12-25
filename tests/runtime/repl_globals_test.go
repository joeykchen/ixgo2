package runtime_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplFailedGlobalEscapes(t *testing.T) {
	for _, tc := range []struct {
		name, setup, publish, read string
	}{
		{"pointer", "var p *int", "p=&x", "*p"},
		{"closure", "var f func() int", "f=func() int{return x}", "f()"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := compiler.NewRepl(nil)
			if _, _, err := r.Eval(tc.setup); err != nil {
				t.Fatal(err)
			}
			prev := r.Program()
			if _, _, err := r.Eval("var x=42;func init(){" + tc.publish + ";panic(1)}"); err == nil || prev != r.Program() {
				t.Fatalf("failed declaration published: %v", err)
			}
			// The name can be reused immediately, but its old storage is
			// still live. A new instance sees only the successful declaration.
			if _, _, err := r.Eval("var x=13"); err != nil {
				t.Fatal(err)
			}
			if _, v, err := r.Eval(tc.read); err != nil || len(v) != 2 || v[0] != 42 {
				t.Fatalf("escaped value %v, %v", v, err)
			}
			fresh, err := r.Program().New()
			if err != nil {
				t.Fatal(err)
			}
			if v, ok := fresh.Global("x"); !ok || v.Int() != 13 {
				t.Fatal("unexpected fresh x", v)
			}
		})
	}
}

func TestReplInterruptedInstall(t *testing.T) {
	r := compiler.NewRepl(nil)
	if _, _, err := r.Eval("var x=42"); err != nil {
		t.Fatal(err)
	}
	before := r.Program()
	r.Instance().SetDebug(func(x.DebugInfo) { panic("interrupt") })
	failure := callbackPanic(func() { r.Eval("var temp=13") })
	r.Instance().SetDebug(nil)
	if failure != "interrupt" || r.Program() != before {
		t.Fatalf("interrupted installation changed program: %v", failure)
	}
}

func TestReplFailedFirstCallback(t *testing.T) {
	var saved func(int) int
	r := compiler.NewRepl(x.Bindings{"save": func(fn func(int) int) { saved = fn }})
	_, _, err := r.Eval(`var x=42
		func save(func(int)int)
		func init(){save(func(n int)int{return x+n}); panic(1)}`)
	if err == nil || saved == nil || r.Instance() != nil {
		t.Fatalf("unexpected first step: %v", err)
	}
	if _, _, err := r.Eval("var x=13"); err != nil {
		t.Fatal(err)
	}
	if got := saved(1); got != 43 {
		t.Fatalf("escaped callback returned %d", got)
	}
}
