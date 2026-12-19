//go:build instruction

package upstream

import (
	"testing"

	"github.com/goplus/ixgo"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayLoadedConstantKinds(t *testing.T) {
	const file = "constant_kinds.go"
	const mode = ixgo.DisableMemo | ixgo.EnableBytecodeDispatch
	src := symbolSource(t, "bytecode_test.go", "TestBytecodeGetConstFloatKind")
	wire, _ := exportSource(t, file, src, mode)
	p := cachedProgram(t, symbolProgram(t, file, src))
	pair := loadedPair(t, wire, mode, p, 1)
	checkConstantKinds(t, pair.ref, p)
}

func TestReplayLoadedPublicSymbols(t *testing.T) {
	const file = "symbols.go"
	const mode = ixgo.DisableMemo | ixgo.EnableBytecodeDispatch
	src := symbolSource(t, "bytecode_test.go", "TestBytecodePublicSymbols")
	wire, _ := exportSource(t, file, src, mode)
	p := cachedProgram(t, symbolProgram(t, file, src))
	for _, budget := range []int{limit, 1} {
		pair := loadedPair(t, wire, mode, p, budget)
		typ, ok := p.Type("Item")
		ref, exists := pair.ref.GetType("Item")
		if !ok || !exists || typ.Name() != "Item" || ref.NumField() != 1 || ref.Field(0).Name != "N" {
			t.Fatal(typ, ref)
		}
		field, found := x.FieldType(typ, 0)
		if !found || field != ref.Field(0).Type {
			t.Fatal(field, ref)
		}
		for _, name := range []string{"Fraction", "Complex"} {
			got, ok := p.Const(name)
			want, exists := pair.ref.GetConst(name)
			if !ok || !exists || got.Kind() != want.Kind() || got.ExactString() != want.ExactString() {
				t.Fatal(name, got, want)
			}
		}
		addr, ok := pair.vm.GlobalAddr("V")
		want, exists := pair.ref.GetVarAddr("V")
		if !ok || !exists || *addr.(*int) != 41 || *want.(*int) != 41 {
			t.Fatal(addr, want)
		}
		f, ok := pair.ref.GetFunc("Add")
		if !ok || f.(func(int) int)(41) != 42 {
			t.Fatal("missing Add")
		}
		pair.checkLoadedInt("Add", 42, 41)
	}
}
