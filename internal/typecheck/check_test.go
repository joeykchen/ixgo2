package typecheck

import (
	"go/ast"
	"go/token"
	"go/types"
	"testing"
)

func TestInfoLifecycle(t *testing.T) {
	info := NewInfo()
	if info.Implicits == nil || info.Selections == nil || info.Types == nil ||
		info.Defs == nil || info.Uses == nil || info.Scopes == nil || info.Instances == nil {
		t.Fatal("NewInfo left a type table nil")
	}

	ident := &ast.Ident{Name: "value"}
	info.Types[ident] = types.TypeAndValue{}
	info.Defs[ident] = types.Universe.Lookup("int")
	info.Uses[ident] = types.Universe.Lookup("int")
	info.Implicits[ident] = types.Universe.Lookup("int")
	info.Instances[ident] = types.Instance{}
	info.Scopes[ident] = types.NewScope(nil, token.NoPos, token.NoPos, "test")
	info.InitOrder = []*types.Initializer{{}}

	if ReuseInfo(info) != info {
		t.Fatal("small info table was not reused")
	}
	if len(info.Types) != 0 || len(info.Defs) != 0 || len(info.Uses) != 0 ||
		len(info.Implicits) != 0 || len(info.Instances) != 0 || len(info.Scopes) != 0 || info.InitOrder != nil {
		t.Fatal("reused info retained type facts")
	}
}
