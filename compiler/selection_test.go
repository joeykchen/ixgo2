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

func TestIndexedFunctionValues(t *testing.T) {
	const src = `import "unique"
	type holder struct{ makers []func(int) unique.Handle[int] }
	func run() int {
		var makeInt func(int) unique.Handle[int] = unique.Make
		h := holder{[]func(int) unique.Handle[int]{makeInt, unique.Make[int]}}
		calls := 0
		index := func() int { calls++; return 1 }
		f := h.makers[index()]
		value := f(20).Value
		return value() + (h.makers[0])(21).Value() + calls
	}`
	checkStatementResult(t, src, 42)
}
