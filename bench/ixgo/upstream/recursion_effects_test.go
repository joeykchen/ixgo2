//go:build recursion

package upstream

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Run the memo round-trip scripts and the two-result fixture under one budget.
// The large integer inputs require reuse. The float controls must preserve
// the order of rounding, so exercise them with a small recursion tree.
func TestReplayMemoEffects(t *testing.T) {
	tested := 0
	for _, tc := range recursionCases(t) {
		var depth int
		switch tc.name {
		case "fib", "pointer", "mutualMethods", "affineMethod", "bitwiseMethod":
			depth = 40
		case "pair":
			depth = 80
		case "floatPointer", "floatMethod":
			depth = 9
		default:
			continue
		}
		tested++
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"memo_roundtrip.go": tc.source}
			p, err := (compiler.Options{Memoize: true}).CompileFiles(files, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Run("source", func(t *testing.T) { tc.checkMemoEffects(t, p, depth) })
			t.Run("loaded", func(t *testing.T) { tc.checkMemoEffects(t, cachedProgram(t, p), depth) })
		})
	}
	if tested != 8 {
		t.Fatalf("expected 8 memo scripts, got %d", tested)
	}
}

func (tc recursionCase) checkMemoEffects(t *testing.T, p *x.Program, depth int) {
	ref := loadReference(t, tc.source)
	fn := bindRecursion(t, p, tc.entry, 10_000)
	for _, n := range []int{depth - 1, depth, depth - 1} {
		want := tc.reference(t, ref, n)
		got, err := fn.Call(x.Int(n))
		if err != nil || !reflect.DeepEqual(got.Interface(), want) {
			t.Fatalf("%s(%d) budget=%d ixgo2=%v, ixgo=%v, err=%v", tc.entry, n, fn.Budget, got.Interface(), want, err)
		}
	}
}

func TestReplayMemoByteOverflow(t *testing.T) {
	scripts := scriptsFor(scanCorpus(t), "interp_memo_test.go", "TestInterpreterAccumulatorUint8Overflow", "main")
	if len(scripts) != 1 {
		t.Fatal(len(scripts))
	}
	src := scripts[0]
	ref := loadReference(t, src)
	p, err := (compiler.Options{Memoize: true}).CompileFiles(map[string]string{"bytes.go": src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, program := range []*x.Program{p, cachedProgram(t, p)} {
		f := bindRecursion(t, program, "f", 10_000)
		for _, n := range []uint8{12, 39, 40} {
			a, b := uint8(250), uint8(250)
			if _, err := ref.RunFunc("f", n, new(uint8), new(uint8), &a); err != nil {
				t.Fatal(err)
			}
			if _, err := f.Call(x.Byte(n), x.Pointer(new(uint8)), x.Pointer(new(uint8)), x.Pointer(&b)); err != nil || a != b {
				t.Fatal(n, a, b, err)
			}
		}
	}
}
