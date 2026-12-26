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

func TestScalarStorageKind(t *testing.T) {
	amount := types.NewNamed(types.NewTypeName(0, nil, "Amount", nil), types.Typ[types.Float32], nil)
	for _, tc := range []struct {
		name string
		typ  types.Type
		want engine.Kind
	}{
		{"int", types.Typ[types.Int], engine.Integer},
		{"uint64", types.Typ[types.Uint64], engine.Integer},
		{"float32", types.Typ[types.Float32], engine.Floating},
		{"float64", types.Typ[types.Float64], engine.Floating},
		{"Amount", amount, engine.Floating},
		{"bool", types.Typ[types.Bool], engine.Boolean},
		{"string", types.Typ[types.String], engine.Void},
		{"struct", types.NewStruct(nil, nil), engine.Void},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := scalarStorageKind(tc.typ); got != tc.want {
				t.Fatalf("scalarStorageKind(%v) = %v, want %v", tc.typ, got, tc.want)
			}

			// A one-value result can use a free temporary of its storage class.
			b := emitter{f: new(engine.Function)}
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

func TestIntegerTypeUsesScalarStorageKind(t *testing.T) {
	if !integerType(types.Typ[types.Int]) || integerType(types.Typ[types.Float64]) {
		t.Fatal("integerType does not follow scalar storage classification")
	}
}

func TestIntegerTupleClassification(t *testing.T) {
	if !integerTuple(types.NewTuple(types.NewVar(0, nil, "x", types.Typ[types.Int]))) {
		t.Fatal("integer tuple was not classified as integer")
	}
	if integerTuple(types.NewTuple(types.NewVar(0, nil, "x", types.Typ[types.Int]), types.NewVar(0, nil, "y", types.Typ[types.Float64]))) {
		t.Fatal("mixed tuple was classified as integer")
	}
}
