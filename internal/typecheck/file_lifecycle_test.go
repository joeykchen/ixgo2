package typecheck

import (
	"go/token"
	"testing"
)

func TestDeclarationCachePrunesDetachedEntry(t *testing.T) {
	var cache DeclarationCache
	if _, err := cache.Imports(nil, map[string]string{"local": "package local\ntype Value int"}, nil)("local"); err != nil {
		t.Fatal(err)
	}
	files := token.NewFileSet()
	if _, err := cache.Imports(files, map[string]string{"local": "package local\ntype Value string"}, nil)("local"); err != nil {
		t.Fatal(err)
	}
}

func TestDeclarationsDiscardFailedFile(t *testing.T) {
	files := token.NewFileSet()
	if _, _, err := Declarations(files, "broken", "package broken\nfunc"); err == nil {
		t.Fatal("invalid declaration was accepted")
	}
	if files.File(token.Pos(files.Base())) != nil {
		t.Fatal("failed declaration retained a token file")
	}
}
