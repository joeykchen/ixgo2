package typecheck

import (
	"go/token"
	"go/types"
	"testing"
)

type importerFunc func(string) (*types.Package, error)

func (f importerFunc) Import(path string) (*types.Package, error) { return f(path) }

func TestDeclarationCacheConvergesSourcesAndFallback(t *testing.T) {
	var cache DeclarationCache
	fallbackCalls := 0
	fallback := importerFunc(func(path string) (*types.Package, error) {
		fallbackCalls++
		return types.NewPackage(path, "fallback"), nil
	})

	files := token.NewFileSet()
	imports := cache.Imports(files, map[string]string{"local": "package local\ntype Value int"}, fallback)
	local, err := imports("local")
	if err != nil || local.Name() != "local" {
		t.Fatalf("local import = %v, %v", local, err)
	}
	if again, err := imports("local"); err != nil || again != local {
		t.Fatalf("cache miss returned %v, %v", again, err)
	}
	if got, err := imports("external"); err != nil || got.Name() != "fallback" || fallbackCalls != 1 {
		t.Fatalf("fallback import = %v, %v, calls=%d", got, err, fallbackCalls)
	}

	imports = cache.Imports(files, map[string]string{"local": "package local\ntype Value string"}, fallback)
	changed, err := imports("local")
	if err != nil || changed == local || changed.Scope().Lookup("Value") == nil {
		t.Fatalf("changed declaration was not rebuilt: %v, %v", changed, err)
	}
}

func TestDeclarationCacheDetachedImports(t *testing.T) {
	var cache DeclarationCache
	imports := cache.Imports(nil, map[string]string{"local": "package local\ntype Value int"}, nil)
	if _, err := imports("local"); err != nil {
		t.Fatal(err)
	}
	if cache.entries["local"].file != nil {
		t.Fatal("detached declaration retained a file position table")
	}
}
