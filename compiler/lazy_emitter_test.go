package compiler

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/vm"
	"github.com/joeykchen/ixgo2/runtime"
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

func BenchmarkCompileSpecializationsLazyEmitter(b *testing.B) {
	const source = `package main
 func tag[T any]() int { return 1 }
 func Run() int { return tag[[1]int]() + tag[[2]int]() + tag[[3]int]() + tag[[4]int]() }`
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Compile("lazy-bench.go", source, nil); err != nil {
			b.Fatal(err)
		}
	}
}

func TestTextLiteralsInternByContent(t *testing.T) {
	b := emitter{f: new(engine.Function)}
	const text = "two independent allocations"
	a := b.literal(0, vm.Str(strings.Clone(text)))
	c := b.literal(0, vm.Str(strings.Clone(text)))
	if a != c || len(b.f.Literals) != 1 || b.f.Literals[0].Val.Text() != text {
		t.Fatal("failed to intern text literals by value")
	}
}
