package compiler

import (
	"go/types"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/regalloc"
)

func TestScalarRegClass(t *testing.T) {
	for _, tc := range []struct {
		kind engine.Kind
		want regalloc.Class
	}{
		{engine.Integer, regalloc.Integer},
		{engine.Int64Kind, regalloc.Integer},
		{engine.Uint64Kind, regalloc.Integer},
		{engine.Floating, regalloc.Float},
		{engine.Float32Kind, regalloc.Float},
		{engine.Boolean, regalloc.Bool},
	} {
		got, ok := scalarRegClass(tc.kind)
		if !ok || got != tc.want {
			t.Fatalf("scalarRegClass(%v) = %v, %v, want %v, true", tc.kind, got, ok, tc.want)
		}
	}
	if _, ok := scalarRegClass(engine.Text); ok {
		t.Fatal("text unexpectedly has a scalar register class")
	}
}

func TestScalarResultReuse(t *testing.T) {
	amount := types.NewNamed(types.NewTypeName(0, nil, "Amount", nil), types.Typ[types.Float32], nil)
	for _, tc := range []struct {
		name string
		typ  types.Type
		want engine.Kind
	}{
		{"int", types.Typ[types.Int], engine.Integer},
		{"uint32", types.Typ[types.Uint32], engine.Integer},
		{"float32", types.Typ[types.Float32], engine.Floating},
		{"float64", types.Typ[types.Float64], engine.Floating},
		{"Amount", amount, engine.Floating},
		{"bool", types.Typ[types.Bool], engine.Boolean},
		{"string", types.Typ[types.String], engine.Void},
		{"struct", types.NewStruct(nil, nil), engine.Void},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A one-value result can use a free temporary of its storage class.
			b := emitter{compiler: &compiler{compilation: new(compilation)}, f: new(engine.Function)}
			args := types.NewTuple(types.NewVar(0, nil, "x", tc.typ))
			mark := b.temps.Mark()
			first := b.temporary(0, tc.want)
			if live := b.tupleBlock(0, args, nil); live == first {
				t.Fatal("tuple reused a live slot")
			}
			b.temps.Restore(mark)
			reuse := tc.want != engine.Void
			if next := b.tupleBlock(0, args, nil); (next == first) != reuse {
				t.Errorf("temporary slot %d, tuple slot %d, want reuse=%t", first, next, reuse)
			}
		})
	}
}
