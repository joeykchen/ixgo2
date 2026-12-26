package compiler

import (
	"go/token"
	"go/types"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

func TestUnnamedParameterSlots(t *testing.T) {
	b := emitter{compiler: &compiler{compilation: &compilation{}}, f: &engine.Function{}}
	for _, name := range []string{"", "_"} {
		b.parameter(types.NewVar(token.NoPos, nil, name, types.Typ[types.Int]))
	}
	if b.f.Size != 2 || len(b.f.Params) != 2 || b.locals != nil {
		t.Fatalf("slots %d, params %v, locals %v", b.f.Size, b.f.Params, b.locals)
	}
}

func TestCapturedSignatureSlots(t *testing.T) {
	const src = `func run() int {
		add := func(_ int, n int) (result int) {
			defer func(){ result += n }()
			n++
			return 1
		}
		return add(7, 40)
	}`
	for _, p := range statePrograms(t, src) {
		if v, err := invokeGoParity(bindProgram(t, p)("run"), 1); err != nil || v.Int() != 42 {
			t.Fatal(v, err)
		}
	}
}

func TestIteratorResultScope(t *testing.T) {
	const src = `func each(y func() bool) { y() }
	func visit[T ~int](n T) int {
		for range each {
			v := func()(r int) {
				for range each {
					defer func(){ r++ }()
					return int(n)
				}
				return 0
			}()
			return v+1
		}
		return 0
	}
	func run() int { return visit(40) }`
	for _, p := range statePrograms(t, src) {
		if v, err := invokeGoParity(bindProgram(t, p)("run"), 1); err != nil || v.Int() != 42 {
			t.Fatal(v, err)
		}
	}
}
