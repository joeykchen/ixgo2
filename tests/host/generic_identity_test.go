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
	// The methods have identical signatures for all type arguments.
	// The recursive pointer must refer back to the original instance.
	const src = `
 type Alias = int
 type Box[T any] struct { N int; Next *Box[T] }
 func (b Box[T]) Get() int { return b.N }
 func (b *Box[T]) Read() int { return b.N }
 type Tag[T, U any] struct{}
 var A Box[Alias]
 var B Box[string]
 var C Box[Tag[Alias, []byte]]
 type Callback = func(s string, raw [2]byte) []uint
 var D Box[map[Alias]Callback]
 func First() any { return Box[int]{N:42} }
 func Nested() any { return &Box[Tag[int, []uint8]]{N:42} }
 func Complex() any { return Box[map[int]func(string, [2]uint8) []uint]{N:42} }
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
	for _, name := range []string{"A", "B", "C", "D"} {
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
	for _, typ := range restored {
		next := typ.Underlying().(*types.Struct).Field(1).Type().(*types.Pointer)
		if next.Elem() != typ {
			t.Fatalf("%s.Next lost recursive identity", typ)
		}
	}
	p := ixgotest.CompileMethods(t, src)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, program)
		for _, declarations := range [][]types.Type{args, restored} {
			checkGenericMethod(t, i, declarations, "First", "Get", 0)
			checkGenericMethod(t, i, declarations, "Nested", "Read", 2)
			checkGenericMethod(t, i, declarations, "Complex", "Get", 3)
		}
	}
}

func checkGenericMethod(t *testing.T, i *x.Instance, declarations []types.Type, factory, name string, want int) {
	t.Helper()
	recv := ixgotest.Invoke(t, i, factory).Interface()
	for j, typ := range declarations {
		obj, _, _ := types.LookupFieldOrMethod(typ, true, nil, name)
		method, err := compiler.FindMethod(i, recv, obj.(*types.Func))
		if j != want {
			if err == nil {
				t.Fatalf("%s accepted %s", factory, obj)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s lookup %s: %v", factory, obj, err)
		}
		if got := ixgotest.Call(t, method.Func()).Int(); got != 42 {
			t.Fatal(got)
		}
	}
}
