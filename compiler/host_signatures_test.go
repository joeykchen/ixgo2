package compiler

import (
	"go/types"
	"reflect"
	"strconv"
	"testing"

	"github.com/joeykchen/ixgo2/runtime"
)

func TestFuncSignaturesFreshDeclarations(t *testing.T) {
	f := func(i int) int { return i }
	b := runtime.Bindings{
		"one":       f,
		"two":       runtime.LinkBinding{Default: f},
		"hidden":    runtime.LinkBinding{Target: f},
		"lib.Three": f,
	}
	first, err := FuncSignatures(b)
	if err != nil || len(first) != 2 {
		t.Fatal(first, err)
	}
	second, err := FuncSignatures(b)
	if err != nil {
		t.Fatal(err)
	}
	one := first["one"]
	for _, other := range []*types.Signature{first["two"], second["one"]} {
		if one == nil || other == nil || one == other || !types.Identical(one, other) {
			t.Fatal("expected distinct declarations of the same function type")
		}
		if one.Params().At(0) == other.Params().At(0) || one.Results().At(0) == other.Results().At(0) {
			t.Fatal("shared parameter or result variable")
		}
	}
}

func TestFuncSignaturesInvalidBindings(t *testing.T) {
	b := runtime.Bindings{}
	for i := range 32 {
		b["F"+strconv.Itoa(i)] = func(int) {}
	}
	for _, bad := range []any{
		(func(int))(nil),
		runtime.LinkBinding{Default: (func(int))(nil)},
		runtime.HostSpec{GoFunc: (func(int))(nil)},
		runtime.Procedure{Signature: reflect.TypeFor[func(int)]()},
	} {
		b["broken"] = bad
		_, want := FuncSignatures(runtime.Bindings{"broken": bad})
		got, err := FuncSignatures(b)
		if got != nil || err == nil || want == nil || err.Error() != want.Error() {
			t.Fatalf("%T: got %v, want %v", bad, err, want)
		}
	}
}

func BenchmarkFuncSignatures(b *testing.B) {
	for _, n := range []int{1, 128, 1024} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			hosts := make(runtime.Bindings, n)
			for i := range n {
				hosts["F"+strconv.Itoa(i)] = func(x int) int { return x + i }
			}
			b.ReportAllocs()
			for b.Loop() {
				if got, err := FuncSignatures(hosts); err != nil || len(got) != n {
					b.Fatal(len(got), err)
				}
			}
		})
	}
}
