package compiler

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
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

func BenchmarkCompileBodylessDeclarations(b *testing.B) {
	var src strings.Builder
	src.WriteString("package main\n")
	for i := range 1024 {
		fmt.Fprintf(&src, "type T%d int\nfunc unused%d() int\n", i, i)
	}
	src.WriteString("func Run() int { return 1 }\n")
	source := src.String()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := (Options{AllowUnused: true}).CompileFiles(map[string]string{"bodyless.go": source}, nil); err != nil {
			b.Fatal(err)
		}
	}
}
