package typekey

import (
	"go/types"
	"testing"
)

func TestInstanceWireIdentity(t *testing.T) {
	pkg := types.NewPackage("example.org/api", "api")
	name := func(n string) *types.Named {
		return types.NewNamed(types.NewTypeName(0, pkg, n, nil), types.Typ[types.Int], nil)
	}
	param := func(id string) *types.TypeParam {
		return types.NewTypeParam(types.NewTypeName(0, pkg, id, nil), types.Universe.Lookup("any").Type())
	}
	pair := name("Pair")
	pair.SetTypeParams([]*types.TypeParam{param("A"), param("B")})
	first := types.NewAlias(types.NewTypeName(0, pkg, "Alias", nil), types.Typ[types.Int])
	arg := types.NewSlice(name("Item"))
	typ, err := types.Instantiate(nil, pair, []types.Type{first, arg}, true)
	if err != nil {
		t.Fatal(err)
	}
	concrete := ConcreteName(typ.(*types.Named))
	if concrete != "Pair[int,[]example.org/api.Item]" {
		t.Fatal(concrete)
	}
	for _, decl := range []types.Type{typ, name(concrete)} {
		if got := Of(decl); got != "example.org/api.Pair[int,[]example.org/api.Item,]" {
			t.Fatal(got)
		}
	}
}

func TestOrdinaryNamesKeepTheirSpelling(t *testing.T) {
	for _, name := range []string{"Box", "Box]", "Box[]", "[int]", "_[int]", "func[int]", "a.b[int]", "Box[int"} {
		n := types.NewNamed(types.NewTypeName(0, nil, name, nil), types.Typ[types.Int], nil)
		if got := Of(n); got != name {
			t.Errorf("%q rewritten as %q", name, got)
		}
	}
}
