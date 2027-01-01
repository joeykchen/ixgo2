package methodset

import (
	"go/types"
	"testing"
)

func TestPromotedMethods(t *testing.T) {
	base := types.NewNamed(types.NewTypeName(0, nil, "Base", nil), types.Typ[types.Int], nil)
	recv := types.NewVar(0, nil, "", types.NewPointer(base))
	for _, name := range []string{"Read", "Write"} {
		base.AddMethod(types.NewFunc(0, nil, name, types.NewSignatureType(recv, nil, nil, nil, nil, false)))
	}
	fields := []*types.Var{
		types.NewField(0, nil, "Base", base, true),
		types.NewField(0, nil, "Read", types.NewSignatureType(nil, nil, nil, nil, nil, false), false),
		types.NewField(0, nil, "Write", types.Typ[types.Int], false),
	}
	row := types.NewStruct(fields[:1], nil)
	if Any(row) {
		t.Fatal("value acquired pointer methods")
	}
	if r, ok := For(types.NewPointer(row)); !ok || r.set != nil {
		t.Fatal("expected deferred lookup for promoted methods")
	}
	masked := types.NewStruct(fields[:2], nil)
	if r, ok := For(types.NewPointer(masked)); !ok || r.set == nil || Lookup(r.set, "Write") == nil {
		t.Fatal("shadowed Read should fall back to the set containing Write")
	}
	if Any(types.NewPointer(types.NewStruct(fields, nil))) {
		t.Fatal("both methods are shadowed")
	}
}
