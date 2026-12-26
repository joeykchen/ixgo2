package typegraph

import (
	"go/token"
	"go/types"
	"testing"
)

func TestStructTagsAndEmbeddedRoundTrip(t *testing.T) {
	pkg := types.NewPackage("example.org/tagged", "tagged")
	metaObj := types.NewTypeName(token.NoPos, pkg, "Meta", nil)
	pkg.Scope().Insert(metaObj)
	meta := types.NewNamed(metaObj, types.NewStruct(nil, nil), nil)
	want := types.NewStruct([]*types.Var{
		types.NewField(token.NoPos, pkg, "ID", types.Typ[types.Int], false),
		types.NewField(token.NoPos, pkg, "Meta", meta, true),
	}, []string{`json:"id"`, `yaml:"meta"`})

	table, err := Encode(want)
	if err != nil {
		t.Fatal(err)
	}
	roots, err := table.Decode()
	if err != nil {
		t.Fatal(err)
	}
	got, ok := roots[0].(*types.Struct)
	if !ok || got.NumFields() != want.NumFields() {
		t.Fatalf("decoded type = %v", roots[0])
	}
	for i := range got.NumFields() {
		if got.Tag(i) != want.Tag(i) || got.Field(i).Embedded() != want.Field(i).Embedded() {
			t.Fatalf("field %d metadata = (%q, %v), want (%q, %v)", i, got.Tag(i), got.Field(i).Embedded(), want.Tag(i), want.Field(i).Embedded())
		}
	}
}

func TestDecodeRejectsBadFieldPackage(t *testing.T) {
	table := Table{
		Packages: []pkg{{Path: "example.org/p", Name: "p"}},
		Nodes: []node{
			{Kind: "basic", Basic: int(types.Int)},
			{Kind: "struct", Fields: []field{{Name: "X", Package: 2, Type: 1}}},
		},
	}
	if roots, err := table.Decode(); err == nil || roots != nil {
		t.Fatalf("accepted invalid field package: roots=%v err=%v", roots, err)
	}
}

func TestMemberIdentity(t *testing.T) {
	table := Table{
		Packages: []pkg{{Path: "a", Name: "a"}, {Path: "b", Name: "b"}},
		Nodes: []node{
			{Kind: "func"},
			{Kind: "struct", Fields: []field{{Name: "_", Type: 1}, {Name: "_", Type: 1}}},
			{Kind: "interface", Methods: []field{{Name: "m", Package: 1, Type: 1}, {Name: "m", Package: 2, Type: 1}}},
		},
	}
	if _, err := table.Decode(); err != nil {
		t.Fatal(err)
	}
	table.Nodes[2].Methods[1].Package = 1
	if _, err := table.Decode(); err == nil {
		t.Fatal("accepted duplicate private method")
	}
}

func TestEmptyFieldLists(t *testing.T) {
	table, err := Encode(types.NewStruct(nil, nil), types.NewInterfaceType(nil, nil).Complete(),
		types.NewSignatureType(nil, nil, nil, nil, nil, false))
	if err != nil {
		t.Fatal(err)
	}
	if table.Nodes[0].Fields == nil || table.Nodes[1].Methods == nil ||
		table.Nodes[2].Fields != nil || table.Nodes[2].Results != nil {
		t.Fatalf("changed empty field lists: %+v", table.Nodes)
	}
}

func TestMethodSignatureAsField(t *testing.T) {
	sig := types.NewSignatureType(nil, nil, nil, nil, nil, false)
	method := types.NewFunc(token.NoPos, nil, "M", sig)
	iface := types.NewInterfaceType([]*types.Func{method}, nil).Complete()
	str := types.NewStruct([]*types.Var{types.NewField(token.NoPos, nil, "F", sig, false)}, nil)
	table, err := Encode(iface, str)
	if err != nil {
		t.Fatal(err)
	}
	roots, err := table.Decode()
	if err != nil {
		t.Fatal(err)
	}
	got := roots[1].(*types.Struct).Field(0).Type().(*types.Signature)
	if got.Recv() == nil || got.Recv().Type() != roots[0] {
		t.Fatal("field lost its signature receiver")
	}
}
