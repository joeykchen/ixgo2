package typegraph

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	"github.com/joeykchen/ixgo2/internal/typetable"
)

func TestNamedCycle(t *testing.T) {
	p := types.NewPackage("example.org/list", "list")
	obj := types.NewTypeName(0, p, "Node", nil)
	p.Scope().Insert(obj)
	n := types.NewNamed(obj, nil, nil)
	n.SetUnderlying(types.NewStruct([]*types.Var{types.NewField(token.NoPos, p, "Next", types.NewPointer(n), false)}, nil))
	a := types.NewAlias(types.NewTypeName(0, p, "Link", nil), n)
	image, err := Encode(nil, n, a)
	if err != nil {
		t.Fatal(err)
	}
	root, err := image.Decode()
	if err != nil {
		t.Fatal(err)
	}
	if root[0] != nil || root[1] == n || root[1] != root[2] || root[1].Underlying().(*types.Struct).Field(0).Type().(*types.Pointer).Elem() != root[1] {
		t.Fatal(root)
	}
	other, err := image.Decode()
	if err != nil || other[1] == root[1] {
		t.Fatal("shared declaration", err)
	}
}

func TestGenericInstanceIdentity(t *testing.T) {
	pkg := types.NewPackage("example.org/box", "box")
	obj := types.NewTypeName(0, pkg, "Box", nil)
	pkg.Scope().Insert(obj)
	param := types.NewTypeParam(types.NewTypeName(0, pkg, "T", nil), types.Universe.Lookup("any").Type())
	field := types.NewField(0, pkg, "Value", param, false)
	box := types.NewNamed(obj, types.NewStruct([]*types.Var{field}, nil), nil)
	box.SetTypeParams([]*types.TypeParam{param})
	instance := func(elem types.Type) types.Type {
		typ, err := types.Instantiate(types.NewContext(), box, []types.Type{types.NewSlice(elem)}, true)
		if err != nil {
			t.Fatal(err)
		}
		return typ
	}
	a, b, c := instance(types.Typ[types.Int]), instance(types.Typ[types.Int]), instance(types.Typ[types.Bool])
	local := func() types.Type {
		o := types.NewTypeName(0, pkg, "Item", nil)
		types.NewScope(pkg.Scope(), 1, 2, "func").Insert(o)
		return types.NewNamed(o, types.Typ[types.Int], nil)
	}
	x, y := local(), local()
	image, err := Encode(a, b, c, instance(x), instance(y), x, y)
	if err != nil {
		t.Fatal(err)
	}
	roots, err := image.Decode()
	if err != nil || roots[0] != roots[1] || roots[1] == roots[2] {
		t.Fatal("specialization identity lost", roots, err)
	}
	if roots[0].(*types.Named).Obj().Name() != "Box[[]int]" || roots[3] == roots[4] || roots[5] == roots[6] {
		t.Fatal("collapsed distinct concrete names", roots)
	}
	for i, v := range roots[3:5] {
		elem := v.Underlying().(*types.Struct).Field(0).Type().(*types.Slice).Elem()
		if !HasLocalScope(v) || v.(*types.Named).Obj().Name() != "Box" || elem != roots[5+i] {
			t.Fatal("lost local type argument", roots)
		}
	}
}

func TestLocalReceiverScope(t *testing.T) {
	pkg := types.NewPackage("test/scope", "scope")
	scope := types.NewScope(pkg.Scope(), 1, 2, "func")
	name := types.NewTypeName(1, pkg, "T", nil)
	scope.Insert(name)
	local := types.NewNamed(name, types.Typ[types.Int], nil)
	recv := types.NewVar(1, pkg, "v", types.NewPointer(local))
	sig := types.NewSignatureType(recv, nil, nil, nil, nil, false)
	if !HasLocalScope(sig) {
		t.Fatal("missed local receiver")
	}
	image, err := Encode(sig, local)
	if err != nil {
		t.Fatal(err)
	}
	roots, err := image.Decode()
	if err != nil {
		t.Fatal(err)
	}
	if !HasLocalScope(roots[0]) || roots[0].(*types.Signature).Recv().Type().(*types.Pointer).Elem() != roots[1] {
		t.Fatal("lost local receiver identity", roots)
	}
}

func TestEmbeddedLocalInterface(t *testing.T) {
	pkg := types.NewPackage("test/embedded", "embedded")
	obj := types.NewTypeName(0, pkg, "I", nil)
	types.NewScope(pkg.Scope(), 1, 2, "func").Insert(obj)
	local := types.NewNamed(obj, types.NewInterfaceType(nil, nil).Complete(), nil)
	if !HasLocalScope(types.NewInterfaceType(nil, []types.Type{local}).Complete()) {
		t.Fatal("missed embedded local interface with no methods")
	}
}

func TestInterfaceMethodIdentity(t *testing.T) {
	const src = `package p
	type I interface{ Next() I }
	type J I
	type K interface{ I }
	type Box[T any] interface{ Get() T }
	var X Box[int]`
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := new(types.Config).Check("p", files, []*ast.File{file}, nil)
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(name string) types.Type { return pkg.Scope().Lookup(name).Type() }
	method := func(t types.Type) *types.Signature { return t.Underlying().(*types.Interface).Method(0).Signature() }
	other, err := types.Instantiate(types.NewContext(), lookup("Box"), []types.Type{types.Typ[types.Int]}, true)
	if err != nil {
		t.Fatal(err)
	}
	image, err := Encode(lookup("J"), lookup("K"), lookup("I"), lookup("X"), method(lookup("I")), other.Underlying())
	if err != nil {
		t.Fatal(err)
	}
	root, err := image.Decode()
	if err != nil {
		t.Fatal(err)
	}
	// Readers predating InterfaceReceiver reject an explicit Receiver here.
	if n := image.Nodes[image.Roots[4]-1]; n.Receiver != nil || n.InterfaceReceiver == nil {
		t.Fatal("incompatible interface method encoding")
	}
	for _, v := range root[:3] {
		if sig := method(v); sig.Recv().Type() != root[2] || sig != root[4] {
			t.Fatalf("%s.Next lost its declaration or signature", v)
		}
	}
	if root[5] != root[3].Underlying() {
		t.Fatal("duplicate instance lost interface identity")
	}
	if sig := method(root[3]); sig.Recv().Type() != root[3] || sig.Results().At(0).Type() != types.Typ[types.Int] {
		t.Fatal("instantiated interface lost its receiver or result")
	}
}

func TestReceiverlessInterfaceMethods(t *testing.T) {
	// Legacy named interfaces and anonymous interfaces both omit the receiver.
	image := Table{
		Roots: []int{1, 2, 3},
		Nodes: []node{
			{Kind: "signature"},
			{Kind: "interface", Methods: []field{{Name: "M", Type: 1}}},
			{Kind: "interface", Methods: []field{{Name: "N", Type: 1}}},
			{Kind: "named", Name: "I", Elem: 3},
		},
	}
	root, err := image.Decode()
	if err != nil {
		t.Fatal(err)
	}
	if root[0].(*types.Signature).Recv() != nil {
		t.Fatal("shared signature changed")
	}
	for _, typ := range root[1:] {
		if typ.(*types.Interface).Method(0).Signature().Recv().Type() != typ {
			t.Fatal("wrong anonymous receiver")
		}
	}
	image.Nodes[0].InterfaceReceiver = &field{Type: 4}
	if _, err := image.Decode(); err == nil {
		t.Fatal("accepted another interface's receiver")
	}
}

func TestChannelDirections(t *testing.T) {
	elem := types.Typ[types.Int]
	channels := []types.Type{
		types.NewChan(types.SendRecv, elem),
		types.NewChan(types.SendOnly, elem),
		types.NewChan(types.RecvOnly, elem),
	}
	table, err := Encode(channels...)
	if err != nil {
		t.Fatal(err)
	}
	wire := typetable.Table(table)
	roots, err := Table(wire).Decode()
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range channels {
		if !types.Identical(roots[i], want) {
			t.Errorf("channel %d decoded as %v, want %v", i, roots[i], want)
		}
	}
}
