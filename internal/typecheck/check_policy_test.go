package typecheck

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"testing"
)

func TestCheckUnusedDeclarationPolicy(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "policy.go", "package policy\nfunc Run() { value := 1; _ = value }", 0)
	if err != nil {
		t.Fatal(err)
	}
	pkg := types.NewPackage("policy", "policy")
	if err := Check(fset, []*ast.File{file}, pkg, nil, NewInfo(), true, ""); err != nil {
		t.Fatalf("allowUnused rejected a clean declaration: %v", err)
	}

	fset = token.NewFileSet()
	file, err = parser.ParseFile(fset, "policy.go", "package policy\nfunc Run() { value := 1 }", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := Check(fset, []*ast.File{file}, types.NewPackage("policy", "policy"), nil, NewInfo(), true, ""); err != nil {
		t.Fatalf("allowUnused retained a soft declaration diagnostic: %v", err)
	}

	if err := Check(token.NewFileSet(), nil, types.NewPackage("policy", "policy"), nil, NewInfo(), false, "go.invalid"); err == nil {
		t.Fatal("invalid language version was accepted")
	}
}
