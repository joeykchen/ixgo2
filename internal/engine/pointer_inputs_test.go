package engine

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/bytecode"
)

func TestScalarPointerKinds(t *testing.T) {
	for k := Void; k <= ArrayKind; k++ {
		nilPtr := k.nilPointer()
		if !(k.IsScalar() || k == AnyKind) {
			if nilPtr != nil {
				t.Errorf("script kind %d exposed %T", k, nilPtr)
			}
			continue
		}
		typ := k.NativeType()
		if reflect.TypeOf(nilPtr) != reflect.PointerTo(typ) || !nilHostPointer(nilPtr) || !k.matchesPointer(nilPtr) {
			t.Errorf("typed nil for %v: %T", typ, nilPtr)
		}
		ptr := reflect.New(typ).Interface()
		if nilHostPointer(ptr) || !k.matchesPointer(ptr) {
			t.Errorf("live pointer %T", ptr)
		}
	}
	type Number int
	type Address *int
	for _, v := range []any{nil, []int(nil), []any{1}, map[int]int{}, (*Slot)(nil), (*struct{})(nil), (*error)(nil), (*Number)(nil), Address(nil)} {
		if k, zero := scalarPointer(v); k != Void || zero || Void.matchesPointer(v) {
			t.Errorf("unexpected scalar pointer %T", v)
		}
	}
}

func BenchmarkPointerInputs(b *testing.B) {
	var image FunctionImage
	f := new(Function)
	for _, elem := range []Kind{Integer, AnyKind, Boolean, Complex128Kind} {
		f.Params = append(f.Params, PointerKind)
		image.Pointers = append(image.Pointers, bytecode.PointerArg[Kind]{Arg: len(f.Params), Elem: elem})
	}
	if err := image.RestoreInputs(f); err != nil {
		b.Fatal(err)
	}
	b.Run("save", func(b *testing.B) {
		out := new(FunctionImage)
		for b.Loop() {
			out.Pointers = out.Pointers[:0]
			if err := out.SaveInputs(f); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("restore", func(b *testing.B) {
		for b.Loop() {
			if err := image.RestoreInputs(f); err != nil {
				b.Fatal(err)
			}
		}
	})
}
