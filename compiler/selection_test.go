package compiler

import (
	"go/types"
	"testing"
)

func TestSelectedFieldFollowsPointerUnderlyingType(t *testing.T) {
	field := types.NewField(0, nil, "Value", types.Typ[types.Int], false)
	structure := types.NewStruct([]*types.Var{field}, nil)
	indirect := types.NewPointer(structure)
	named := types.NewNamed(types.NewTypeName(0, nil, "Record", nil), indirect, nil)

	got, isIndirect := selectedField(named, 0)
	if !types.Identical(got, types.Typ[types.Int]) || !isIndirect {
		t.Fatalf("selected field = (%v, %v), want (int, true)", got, isIndirect)
	}
}
