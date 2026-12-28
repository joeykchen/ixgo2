package engine

import (
	"reflect"
	"strconv"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
)

// Every registered representation must reach the same layout through its
// slice or an element pointer. Several script kinds share each of []Slot and []any.
func TestArrayBacking(t *testing.T) {
	for i := range sequences {
		s := &sequences[i]
		if s.array == nil {
			continue
		}
		a := s.array.zero(1)
		v := reflect.ValueOf(a)
		ops := storedArray(a)
		if ops == nil || storedArray(v.Index(0).Addr().Interface()) != ops ||
			reflect.TypeOf(ops.zero(0)) != v.Type() {
			t.Fatalf("missing storage for %s (%T)", Kind(i), a)
		}
		if s.Elem.IsScalar() {
			typ := v.Type().Elem()
			if hostScalar(typ) != s.Elem || s.Elem.NativeType() != typ {
				t.Fatalf("native scalar %s", typ)
			}
		}
		k := ArrayOf(s.Elem, 1)
		if s.Elem == Structure {
			a = []Slot{{X: Fields{}}}
		}
		if s.Elem == ArrayKind {
			a = []Slot{{X: []int{}}}
		}
		if got, _, err := imageArrayKind(a, k); err != nil || got != k {
			t.Errorf("template %s: %s, %v", k, got, err)
		}
		empty := ArrayOf(s.Elem, 0)
		if got, _, err := imageArrayKind(s.array.zero(0), empty); err != nil || got != empty {
			t.Errorf("empty template %s: %s, %v", s.Elem, got, err)
		}
	}
}

func TestGlobalAddressLayouts(t *testing.T) {
	for k := Integer; k <= ArrayKind; k++ {
		var slot Slot
		before := pointerKey(Slot{X: &slot})
		ptr := k.globalAddress(&slot)
		if !k.IsScalar() && !(k.IsSlice() && k.Sequence().Elem.IsScalar()) {
			if ptr != nil {
				t.Errorf("unexpected global address for %d", k)
			}
			continue
		}
		if reflect.TypeOf(ptr) != reflect.PointerTo(k.NativeType()) || k.globalAddress(&slot) != ptr {
			t.Fatalf("%s: unstable or incorrect address %T", k, ptr)
		}
		if before != pointerKey(Slot{X: &slot}) {
			t.Fatalf("%s: pointer key changed after exposure", k)
		}
		// On 32-bit targets the VM boxes complex128 components.
		if k.IsScalar() && (strconv.IntSize == 64 || !k.IsComplex()) {
			if n := testing.AllocsPerRun(50, func() {
				storage.Store(&slot, storage.Read(slot))
			}); n != 0 {
				t.Errorf("%s: shared scalar allocated %g objects", k, n)
			}
		}
	}
}

func TestArrayTemplateStorage(t *testing.T) {
	for _, x := range []any{
		nil, new(int), []int(nil), []Slot(nil),
		[]Slot{{X: new(int)}}, []Slot{{X: []int(nil)}}, []Slot{{X: []struct{ N int }{}}},
	} {
		if _, _, err := imageArrayKind(x, Void); err == nil {
			t.Errorf("accepted invalid template %#v", x)
		}
	}
	for _, k := range []Kind{ArrayOf(ByteKind, 1), ArrayOf(Integer, 0), ArrayOf(ReferenceKind, 1)} {
		if _, _, err := imageArrayKind([]int{1}, k); err == nil {
			t.Errorf("accepted []int as %s", k)
		}
	}
}

func BenchmarkArrayBacking(b *testing.B) {
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"int", []int{1}}, {"data", []Slot{{}}}, {"text", []string{"a"}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = storedArray(tc.value)
			}
		})
	}
}
