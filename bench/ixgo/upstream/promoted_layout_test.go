package upstream

import (
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"testing"

	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayPromotedInstances(t *testing.T) {
	report := scanCorpus(t)
	a, b := []string{fs.FileMode(11).String()}, []string{fs.FileMode(22).String()}
	for _, tc := range []struct {
		name          string
		first, second []string
	}{
		{"TestPromotedMethodLayoutSameIndexDifferentOffsets", a, b},
		{"TestPromotedMethodLayoutReverseOrder", b, a},
		{"TestPromotedMethodLayoutDifferentIndices", a, b},
		{"TestPromotedMethodLayoutIdentical", a, a},
		{"TestInterpretedPromotedMethodSharing", []string{"firstA", "firstB", "firstC", "firstD"}, []string{"secondA", "secondB", "secondC", "secondD"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sources := scriptsFor(report, "interp_test.go", tc.name+"/generated", "main")
			// Recreate the original loading order after source deduplication.
			switch tc.name {
			case "TestPromotedMethodLayoutReverseOrder":
				slices.Reverse(sources)
			case "TestPromotedMethodLayoutDifferentIndices":
				leading := scriptsFor(report, "interp_test.go", tc.name, "main")
				sources = append(leading, sources...)
			case "TestPromotedMethodLayoutIdentical":
				sources = append(sources, sources...)
			}
			if len(sources) != 2 {
				t.Fatalf("expected two sources, got %d", len(sources))
			}
			check := promotedMethods(t, sources[0], tc.first)
			t.Run("both", func(t *testing.T) {
				other := promotedMethods(t, sources[1], tc.second)
				check(t)
				other(t)
			})
			check(t) // the second reference and its bound handles are now released
		})
	}
}

func promotedReceivers(t *testing.T, v any, n int) []any {
	t.Helper()
	values, ok := v.([]any)
	if !ok {
		values = []any{v}
	}
	if len(values) != n {
		t.Fatalf("New returned %d receivers, want %d", len(values), n)
	}
	return values
}

// Bind on the returned objects without adding a bridge to the upstream script.
func promotedMethods(t *testing.T, src string, want []string) func(*testing.T) {
	t.Helper()
	ref := loadReference(t, src)
	v, err := ref.RunFunc("New")
	if err != nil {
		t.Fatal(err)
	}
	refs := promotedReceivers(t, v, len(want))
	var methods []*x.Func
	p := symbolProgram(t, "main.go", src)
	for _, q := range []*x.Program{p, cachedProgram(t, p)} {
		i := matrixInstance(t, q)
		for _, budget := range []int{limit, 1} {
			obj, err := instructionCall(t, i, budget, "New")
			if err != nil {
				t.Fatal(err)
			}
			for _, receiver := range promotedReceivers(t, obj.Interface(), len(want)) {
				method, err := i.BindMethod(receiver, "String")
				if err != nil {
					t.Fatal(err)
				}
				f := method.Func()
				f.Budget = budget
				methods = append(methods, f)
				t.Cleanup(func() {
					if err := f.Release(); err != nil {
						t.Error(err)
					}
				})
			}
		}
	}
	return func(t *testing.T) {
		t.Helper()
		for j, obj := range refs {
			s, ok := obj.(fmt.Stringer)
			if !ok || s.String() != want[j] || reflect.ValueOf(obj).MethodByName("String").Call(nil)[0].String() != want[j] {
				t.Fatalf("ixgo receiver %d %T: want %s", j, obj, want[j])
			}
		}
		for j, f := range methods {
			got, err := invoke(f, f.Budget)
			if err != nil || got.Text() != want[j%len(want)] {
				t.Fatalf("ixgo2 receiver %d budget %d: got %v (%v), want %s", j, f.Budget, got, err, want[j%len(want)])
			}
		}
	}
}
