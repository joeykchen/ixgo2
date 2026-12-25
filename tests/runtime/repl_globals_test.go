package runtime_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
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
			if _, _, err := r.Eval("var y=13"); err != nil {
				t.Fatal(err)
			}
			if _, v, err := r.Eval(tc.read); err != nil || len(v) != 2 || v[0] != 42 {
				t.Fatalf("escaped value %v, %v", v, err)
			}
		})
	}
}
