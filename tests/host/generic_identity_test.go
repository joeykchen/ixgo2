package host_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/typegraph"
)

func TestFindMethodGenericArchive(t *testing.T) {
	const src = `
 type Alias = int
 type Box[T any] struct { N int }
 func (b Box[T]) Get() int { return b.N }
 func (b *Box[T]) Read() int { return b.N }
 type Tag[T, U any] struct{}
 var A Box[Alias]
 var B Box[string]
 var C Box[Tag[Alias, []byte]]
 func First() any { return Box[int]{42} }
 func Nested() any { return &Box[Tag[int, []uint8]]{42} }
 `
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, "host.go", "package main\n"+src, 0)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := new(types.Config).Check("main", fs, []*ast.File{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var args []types.Type
	for _, name := range []string{"A", "B", "C"} {
		args = append(args, pkg.Scope().Lookup(name).Type())
	}
	table, err := typegraph.Encode(args...)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := table.Decode()
	if err != nil {
		t.Fatal(err)
	}
	p := ixgotest.CompileMethods(t, src)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, program)
		for _, tt := range []struct {
			make, method string
			want         int
		}{{"First", "Get", 0}, {"Nested", "Read", 2}} {
			recv := ixgotest.Invoke(t, i, tt.make).Interface()
			for _, set := range [][]types.Type{args, restored} {
				for j, typ := range set {
					obj, _, _ := types.LookupFieldOrMethod(typ, true, nil, tt.method)
					method, err := compiler.FindMethod(i, recv, obj.(*types.Func))
					if j != tt.want {
						if err == nil {
							t.Fatalf("%s accepted %s", tt.make, obj)
						}
					} else if err != nil {
						t.Fatalf("%s lookup %s: %v", tt.make, obj, err)
					} else if got := ixgotest.Call(t, method.Func()).Int(); got != 42 {
						t.Fatal(got)
					}
				}
			}
		}
	}
}
