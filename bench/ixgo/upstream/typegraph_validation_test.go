package upstream

import (
	"go/types"
	"testing"

	"github.com/joeykchen/ixgo2/typegraph"
)

func TestReplayGraphValidation(t *testing.T) {
	p := wirePackage(t, graphTests, "TestBytecodeTypesUnsupported")
	for _, name := range []string{"Box", "F", "C"} {
		if _, e := typegraph.Encode(p.Scope().Lookup(name).Type()); e == nil {
			t.Fatal("accepted", name)
		}
	}
	tp := types.NewTypeParam(types.NewTypeName(0, nil, "T", nil), types.NewInterfaceType(nil, nil))
	if _, e := typegraph.Encode(tp); e == nil {
		t.Fatal("accepted type parameter")
	}
	p = wirePackage(t, graphTests, "TestTypeValidationAPIs")
	var ts []types.Type
	for _, name := range []string{"I", "N", "F"} {
		ts = append(ts, p.Scope().Lookup(name).Type())
	}
	roundTripTypes(t, ts, func(t *testing.T, got []types.Type) {
		if len(got) != len(ts) || got[0].(*types.Named).Obj().Pkg().Scope().Lookup("N").Type() != got[1] {
			t.Fatal(got)
		}
	})
}
func TestReplayGraphAdditional(t *testing.T) {
	p := wirePackage(t, graphTests, "TestBytecodeAdditionalTypeRoundTrips")
	implicit := types.NewInterfaceType(nil, []types.Type{p.Scope().Lookup("I").Type()})
	implicit.MarkImplicit()
	implicit.Complete()
	ts := []types.Type{types.Universe.Lookup("error").Type(), types.NewArray(types.Typ[types.Int], 4), types.NewChan(types.RecvOnly, types.Typ[types.String]), types.NewTuple(types.NewVar(0, nil, "", types.Typ[types.Int])), p.Scope().Lookup("N").Type(), p.Scope().Lookup("J").Type(), implicit}
	roundTripTypes(t, ts, func(t *testing.T, got []types.Type) {
		for j, v := range got {
			if types.TypeString(v, nil) != types.TypeString(ts[j], nil) {
				t.Fatal(v, ts[j])
			}
		}
		if !got[len(got)-1].(*types.Interface).IsImplicit() {
			t.Fatal("implicit interface lost")
		}
	})
}
