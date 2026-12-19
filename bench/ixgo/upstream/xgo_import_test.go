package upstream

import (
	"go/token"
	"go/types"
	"sync"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/ixgo/xgobuild"
	"github.com/joeykchen/ixgo2/xgofront"
)

const coverPath = "ixgo.test/coverimp"

func coverPackage() *types.Package {
	p := types.NewPackage(coverPath, "coverimp")
	p.MarkComplete()
	return p
}

var registerCover = sync.OnceFunc(func() {
	ixgo.RegisterPackage(&ixgo.Package{
		Name: "coverimp", Path: coverPath,
		Import: func(*token.FileSet, map[string]*types.Package) (*types.Package, error) {
			return coverPackage(), nil
		},
	})
})

func repeatedImport(t *testing.T, imp types.Importer, path string) *types.Package {
	t.Helper()
	first, err := imp.Import(path)
	if err != nil || first == nil {
		t.Fatal(path, err)
	}
	if again, err := imp.Import(path); err != nil || again != first {
		t.Fatalf("%T did not reuse %s: %v", imp, path, err)
	}
	return first
}

func TestReplayXGoImports(t *testing.T) {
	name, data := directoryScript(t)
	registerCover()
	for _, mode := range []ixgo.Mode{0, xgobuild.StaticLoad} {
		ref := xgobuild.NewContext(ixgo.NewContext(mode))
		cfg := xgofront.Config{Importer: xgofront.Packages{coverPath: coverPackage()}}
		tree, err := cfg.AST(map[string][]byte{name: data})
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"fmt", coverPath} {
			x := repeatedImport(t, ref, path)
			y := repeatedImport(t, tree.Imports, path)
			if x.Path() != y.Path() || x.Name() != y.Name() {
				t.Fatal(mode, x, y)
			}
		}
		for _, imp := range []types.Importer{ref, tree.Imports} {
			if _, err := imp.Import(coverPath + "/missing"); err == nil {
				t.Fatalf("%T accepted missing package", imp)
			}
		}
	}
}
