package upstream

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	"github.com/joeykchen/ixgo2/typegraph"
)

const graphTests = "internal/bytecode/types_test.go"

func specialize(t *testing.T, origin, arg types.Type) types.Type {
	t.Helper()
	x, err := types.Instantiate(types.NewContext(), origin, []types.Type{arg}, true)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func TestReplayGenericGraph(t *testing.T) {
	for _, name := range []string{"TestBytecodeGenericInstanceIdentity", "TestBytecodeLocalGenericInstance", "TestTypeGraphIdentity"} {
		t.Run(name, func(t *testing.T) {
			p := wirePackage(t, graphTests, name)
			instance := func(arg types.Type) types.Type { return specialize(t, p.Scope().Lookup("Box").Type(), arg) }
			var ts []types.Type
			switch name {
			case "TestBytecodeGenericInstanceIdentity":
				ts = []types.Type{instance(types.Typ[types.String]), instance(types.Typ[types.String]), instance(types.Typ[types.Int])}
			case "TestBytecodeLocalGenericInstance":
				for range 2 {
					pkg := types.NewPackage("wire", "wire")
					arg := types.NewNamed(types.NewTypeName(0, pkg, "L", nil), types.Typ[types.Int], nil)
					ts = append(ts, instance(types.NewMap(types.Typ[types.String], types.NewSlice(arg))))
				}
			case "TestTypeGraphIdentity":
				for _, id := range []string{"Node", "B", "S"} {
					ts = append(ts, p.Scope().Lookup(id).Type())
				}
			}
			roundTripTypes(t, ts, func(t *testing.T, got []types.Type) {
				if got[0] == got[len(got)-1] {
					t.Fatal("merged different arguments")
				}
				switch name {
				case "TestBytecodeGenericInstanceIdentity":
					if got[0] != got[1] || got[0].Underlying().(*types.Struct).Field(0).Type().(*types.Pointer).Elem() != got[0] {
						t.Fatal("recursive instance")
					}
				case "TestBytecodeLocalGenericInstance":
					for _, v := range got {
						obj := v.(*types.Named).Obj()
						if obj.Name() != "Box" || obj.Parent() == obj.Pkg().Scope() {
							t.Fatal(obj)
						}
					}
				case "TestTypeGraphIdentity":
					if got[1] == got[2] || got[0].Underlying().(*types.Struct).Field(0).Type().(*types.Pointer).Elem() != got[0] {
						t.Fatal("graph identity")
					}
				}
			})
		})
	}
}

func TestReplayGraphScopes(t *testing.T) {
	lines := scriptsFor(scanCorpus(t), "bytecode_test.go", "TestBytecodeTypesLocalIdentity", "wire")
	if len(lines) != 1 {
		t.Fatal(len(lines))
	}
	files := token.NewFileSet()
	f, e := parser.ParseFile(files, "locals.go", lines[0], parser.SkipObjectResolution)
	if e != nil {
		t.Fatal(e)
	}
	info := &types.Info{Defs: map[*ast.Ident]types.Object{}}
	p, e := new(types.Config).Check("test/localidentity", files, []*ast.File{f}, info)
	if e != nil {
		t.Fatal(e)
	}
	var roots []types.Type
	for n := range ast.Preorder(f) {
		if spec, ok := n.(*ast.TypeSpec); ok {
			roots = append(roots, info.Defs[spec.Name].Type())
		}
	}
	if len(roots) != 4 || roots[0] != p.Scope().Lookup("T").Type() {
		t.Fatal(roots)
	}
	roundTripTypes(t, roots, func(t *testing.T, got []types.Type) {
		seen := map[*types.Scope]bool{}
		for j, v := range got {
			obj := v.(*types.Named).Obj()
			scope := obj.Parent()
			if scope == nil || seen[scope] || scope.Lookup("T") != obj || typegraph.HasLocalScope(v) != (j != 0) {
				t.Fatal(j, obj)
			}
			seen[scope] = true
		}
		if !types.Identical(got[1].Underlying(), got[3].Underlying()) || types.Identical(got[1], got[3]) {
			t.Fatal("same-shape locals")
		}
	})
}
func TestReplayGraphLocalArguments(t *testing.T) {
	p := wirePackage(t, graphTests, "TestTypeHasLocalScope")
	box := p.Scope().Lookup("Box").Type()
	global := types.NewTypeName(0, p, "Global", nil)
	types.NewNamed(global, types.Typ[types.Int], nil)
	p.Scope().Insert(global)
	local := types.NewNamed(types.NewTypeName(0, p, "Local", nil), types.Typ[types.Int], nil)
	wrap := func(arg types.Type) types.Type { return specialize(t, box, arg) }
	for _, typ := range []types.Type{global.Type(), local} {
		want := typ == local
		tuple := types.NewTuple(types.NewVar(0, p, "", global.Type()), types.NewVar(0, p, "", typ))
		fn := types.NewSignatureType(nil, nil, nil, tuple, nil, false)
		iface := types.NewInterfaceType([]*types.Func{types.NewFunc(0, p, "M", fn)}, nil).Complete()
		for _, arg := range []types.Type{typ, types.NewPointer(typ), types.NewArray(typ, 2), types.NewChan(types.SendRecv, typ), types.NewSlice(typ),
			types.NewMap(typ, global.Type()), types.NewMap(global.Type(), typ), types.NewStruct([]*types.Var{types.NewField(0, p, "X", global.Type(), false), types.NewField(0, p, "Y", typ, false)}, nil), tuple, fn, types.NewSignatureType(nil, nil, nil, nil, tuple, false), iface, wrap(wrap(typ)), types.NewAlias(types.NewTypeName(0, p, "Alias", nil), typ)} {
			if typegraph.HasLocalScope(arg) != want {
				t.Fatalf("scope %v wanted local %t", arg, want)
			}
		}
	}
	if typegraph.HasLocalScope(types.Typ[types.Int]) || typegraph.HasLocalScope(types.NewSignatureType(nil, nil, nil, nil, nil, false)) {
		t.Fatal("unscoped type")
	}
}
