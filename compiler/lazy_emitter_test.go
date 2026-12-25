package compiler

import (
	"github.com/joeykchen/ixgo2/runtime"
	"testing"
)

func TestEmitterLazyTablesWithParametersAndLiterals(t *testing.T) {
	p, err := Compile("lazy.go", `package main
 func add(x int) int { return x + 1 }
 func Run() int { return add(41) }`, nil)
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
	v, err := f.Call()
	if err != nil || v.Int() != 42 {
		t.Fatal(v, err)
	}
	if _, err := runtime.MarshalBytecode(p); err != nil {
		t.Fatal(err)
	}
}
