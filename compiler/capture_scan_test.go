package compiler

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

func TestCaptureScanRetainsClosureAndAddressSemantics(t *testing.T) {
	checkStatementResult(t, `func run() int {
		x := 41
		f := func() int { return x }
		p := &x
		*p++
		return f()
	}`, 42)
}

func TestIteratorCaptureScopes(t *testing.T) {
	const src = `
	func callerOnly(iter func(func() bool)) { for range iter {} }
	func run() int {
		n := 1
		var iter func(func(int, int) bool)
		apply := func() int {
			i, a := 0, []int{0, 0}
			for i, a[i] = range iter {
				func() { n++ }()
			}
			return n + i + a[0]
		}
		iter = func(yield func(int, int) bool) { yield(1, 8) }
		return apply()
	}`
	for _, p := range statePrograms(t, src) {
		checkStatementBudgets(t, p, 11)
		for _, in := range compiledFunc(p, "callerOnly").Code {
			if in.Op == engine.OpBox || in.Op == engine.OpHeapObject {
				t.Fatal("the iterator expression must stay outside the yield closure")
			}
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
