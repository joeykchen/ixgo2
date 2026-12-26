package compiler

import (
	"go/types"
	"testing"
)

func TestContainerSignatureIdentity(t *testing.T) {
	key := func(t types.Type) string {
		var k signatureKey
		k.Add(t)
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

func TestRecursiveReflectedSignatures(t *testing.T) {
	const src = `import "reflect"
	type Node struct{ Next *Node }
	type Alias = Node
	type Link = func(node Alias, tail ...Alias) (Alias, int)
	type Identity = func(Alias) Alias
	func run() bool {
		n := reflect.TypeOf(Node{})
		if n.Field(0).Type.Elem() != n { return false }
		var f Link
		var g Identity
		t := reflect.TypeOf(f)
		return t.In(0) == n && t.In(1).Elem() == n && t.Out(0) == n &&
			t.String() == "func(main.Node, ...main.Node) (main.Node, int)" &&
			reflect.TypeOf(g).String() == "func(main.Node) main.Node"
	}`
	for _, p := range statePrograms(t, src) {
		if v, err := invokeGoParity(bindProgram(t, p)("run"), 1); err != nil || !v.Bool() {
			t.Fatal(v, err)
		}
	}
}
