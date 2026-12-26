package gofront

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	"github.com/joeykchen/ixgo2/internal/typecheck"
)

func TestInstanceScope(t *testing.T) {
	const src = `package p
	type box[T any] struct{ value T }
	func get[T any](v T) T {_ = len([]T{v}); return box[T]{v}.value}
	var a, b = get(1), get("two")`
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, "p.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	pkg := types.NewPackage("test/p", "p")
	info := typecheck.NewInfo()
	if err := typecheck.Check(files, []*ast.File{file}, pkg, nil, info, false, ""); err != nil {
		t.Fatal(err)
	}
	d := file.Decls[1].(*ast.FuncDecl)
	fn := info.Defs[d.Name].(*types.Func)
	template := NewTemplate(d, fn, info.Scopes[file], info)
	want := pkg.Scope().NumChildren()
	checked := 0
	for id, inst := range info.Instances {
		if info.Uses[id] != fn {
			continue
		}
		s, _, err := template.Instantiate(fn, inst)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.Check(files); err != nil {
			t.Fatal(err)
		}
		checked++
	}
	if checked != 2 || template.view.body != d.Body {
		t.Fatal("ordinary slice length must keep the original checking view")
	}
	if got := pkg.Scope().NumChildren(); got != want {
		t.Fatalf("package retained %d instance scopes", got-want)
	}
}
