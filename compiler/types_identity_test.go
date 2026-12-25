package compiler

import (
	"go/types"
	"testing"
)

func TestContainerSignatureIdentity(t *testing.T) {
	key := func(t types.Type) string {
		var k signatureKey
		k.add(t)
		return k.String()
	}
	integer := types.Typ[types.Int]
	alias := types.NewAlias(types.NewTypeName(0, nil, "Alias", nil), integer)
	nested := func(x types.Type, dir types.ChanDir) types.Type {
		return types.NewMap(x, types.NewChan(dir, types.NewSlice(types.NewPointer(types.NewArray(x, 3)))))
	}
	const want = "map[int]chan2 []*[3]int"
	for _, elem := range []types.Type{integer, alias} {
		if got := key(nested(elem, types.RecvOnly)); got != want {
			t.Errorf("signature %q, want %q", got, want)
		}
		if key(nested(elem, types.SendOnly)) == want {
			t.Error("channel direction was lost")
		}
	}
}
