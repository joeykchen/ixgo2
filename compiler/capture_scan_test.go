package compiler

import (
	"github.com/joeykchen/ixgo2/internal/engine"
	"testing"
)

func TestCaptureScanRetainsClosureAndAddressSemantics(t *testing.T) {
	p, err := Compile("capture.go", `package main
 func Run() int { x:=41; f:=func() int { return x }; p:=&x; return f()+*p }`, nil)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	f, err := i.Bind("Run")
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.Call()
	if err != nil || got.Int() != 82 {
		t.Fatal(got, err)
	}
	for _, fn := range engine.CodeOf(p).Funcs {
		if fn.Name == "Run$1" && len(fn.Captures) == 0 {
			t.Fatal("closure capture was dropped")
		}
	}
}
