package upstream

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/ixgo/xgobuild"
	"github.com/joeykchen/ixgo2/xgofront"
)

func (dep sourceImport) checkTypes(t *testing.T, imp types.Importer) *types.Package {
	t.Helper()
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, dep.file, dep.src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := (&types.Config{Importer: imp}).Check(dep.path, fs, []*ast.File{f}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return pkg
}

// Upstream also registers packages with no original exports to override.
func TestReplayXGoRegisteredPackages(t *testing.T) {
	for _, tc := range []struct {
		test string
		mode ixgo.Mode
	}{
		{"TestClassKindAndRegister", 0}, {"TestBuildDirAndParseAPIs", xgobuild.NormalizeExport},
	} {
		t.Run(tc.test, func(t *testing.T) {
			var path, src string
			for n := range ast.Preorder(fixtureBlock(t, gshTests, tc.test)) {
				if call, ok := n.(*ast.CallExpr); ok && types.ExprString(call.Fun) == "RegisterPackagePatch" {
					path = fixtureString(t, call.Args[1])
					src = fixtureString(t, call.Args[2])
				}
			}
			if path == "" || src == "" {
				t.Fatal("missing patch")
			}
			ctx := ixgo.NewContext(tc.mode)
			if err := xgobuild.RegisterPackagePatch(ctx, path, src); err != nil {
				t.Fatal(err)
			}
			dep := sourceImport{path, "patch.go", src}
			cfg := xgofront.Config{SourceDirs: dep.sourceDirs()}
			name, data := directoryScript(t)
			tree, err := cfg.AST(map[string][]byte{name: data})
			if err != nil {
				t.Fatal(err)
			}
			got := repeatedImport(t, tree.Imports, path)
			if !got.Complete() || got.Path() != path || tree.Dependencies[path].Files[dep.file] != src {
				t.Fatal(got, tree.Dependencies)
			}
			isolated, err := (xgofront.Config{}).AST(map[string][]byte{name: data})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := isolated.Imports.Import(path); err == nil {
				t.Fatal("package leaked")
			}
		})
	}
}
