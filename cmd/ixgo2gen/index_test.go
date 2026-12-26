package main

import (
	"errors"
	"go/ast"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/buildcfg"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
	"github.com/joeykchen/ixgo2/xgofront"
)

func packageExports(path string, dir fs.FS, names ...string) exportFiles {
	exports := newExports(sourcefs.Context{})
	exports.Dirs[path] = dir
	exports.GoFiles[path] = names
	return exports
}

func TestDeclarationSnapshot(t *testing.T) {
	const path = "example.org/test"
	files := fstest.MapFS{"api.go": {Data: []byte("package test; func First() {}")}}
	load := func() exportFiles { return packageExports(path, files, "api.go") }
	exports := load()
	first := exports.valueDecls(path)["First"].FuncDecl
	files["api.go"].Data = []byte("package test; func Second() {}")
	if first == nil || exports.valueDecls(path)["First"].FuncDecl != first {
		t.Fatal("repeated discovery must reuse the same parsed function")
	}
	if load().valueDecls(path)["Second"].FuncDecl == nil {
		t.Fatal("stale declarations crossed generation runs")
	}
}

func BenchmarkValueDecls(b *testing.B) {
	files := fstest.MapFS{"api.go": {Data: []byte("package test; type T int; func (t *T) Inc() { *t++ }; func First() {}")}}
	for b.Loop() {
		exports := packageExports("test", files, "api.go")
		for range 3 {
			if exports.valueDecls("test")["T.Inc"].FuncDecl == nil {
				b.Fatal("missing method")
			}
		}
	}
}

func TestDiscoverySharesSource(t *testing.T) {
	const path = "example.org/test"
	files := fstest.MapFS{
		"hints.go":  {Data: []byte("package test\n//ixgo:exclude\nfunc Hidden() {}")},
		"shared.go": {Data: []byte("//ixgo:source\npackage test\nfunc Shared() {}")},
		"plain.go":  {Data: []byte("package test; func Ordinary() {}")},
	}
	exports := packageExports(path, files, "hints.go", "shared.go", "plain.go")
	var m manifest
	group := packageBindings{Path: path}
	if err := readHints(&group, exports, exports.GoFiles[path]); err != nil {
		t.Fatal(err)
	}
	clear(files)
	decls := exports.valueDecls(path)
	m.Bindings = []packageBindings{group}
	if err := m.bindSourceImports(".", exports); err != nil {
		t.Fatal(err)
	}
	shared, err := exports.Source(path, "shared.go", "")
	if err != nil || len(decls) != 3 || decls["Shared"].FuncDecl != shared.Tree.Decls[0] {
		t.Fatal("lost shared syntax or source bytes during value inference")
	}
	// Emission may consume cached files only when selected as script sources.
	pkg := checkPackage(t, path, "package test", nil)
	g := newGenerator()
	if err := g.addSources(pkg, group, nil, exports.Index); err != nil {
		t.Fatal(err)
	}
	if got := g.stubs[path].files; len(got) != 1 || string(got["shared.go"].data) != string(shared.Data) {
		t.Fatalf("unexpected source grants: %v", got)
	}
}

func TestFunctionProjection(t *testing.T) {
	const path = "example.org/test"
	const code = "package test; type Item struct{}; func (Item) Get(){}; func Get[T any](v T) T {return v}"
	exports := packageExports(path, fstest.MapFS{"api.go": {Data: []byte(code)}}, "api.go")
	decls := exports.valueDecls(path)
	d := sourceDiscovery{exports: exports}
	pkg := checkPackage(t, path, code, nil)
	if err := d.projectSource(&packageBindings{Path: path}, pkg, "api.go", []*ast.FuncDecl{decls["Get"].FuncDecl}); err != nil {
		t.Fatal(err)
	}
	native, err := exports.Source(path, "api.go", "")
	if err != nil || string(native.Data) != code || len(native.Tree.Decls) != 3 {
		t.Fatalf("projection changed the native source: %s, %v", native.Data, err)
	}
	script, err := exports.Script(path, "api.go")
	if err != nil || len(script.Tree.Decls) != 1 || !strings.Contains(string(script.Data), "Get[T any]") {
		t.Fatalf("unexpected projection: %s, %v", script.Data, err)
	}
}

type extensionFS struct {
	fstest.MapFS
	reads map[string]int
}

func (f extensionFS) ReadFile(name string) ([]byte, error) {
	f.reads[name]++
	return f.MapFS.ReadFile(name)
}

func TestExtensionFileSelection(t *testing.T) {
	const path = "fixture/api"
	ctx, err := sourcefs.NewContext(buildcfg.Target{GOOS: "js", GOARCH: "wasm"}, []string{"feature"})
	if err != nil {
		t.Fatal(err)
	}
	exports := newExports(ctx)
	exports.Importer = xgofront.Packages{path: checkPackage(t, path, "package api", nil)}
	root := extensionFS{fstest.MapFS{
		"_script/_hidden.go":       {Data: []byte("invalid")},
		"_script/.hidden.go":       {Data: []byte("invalid")},
		"_script/a_test.go":        {Data: []byte("invalid")},
		"_script/a_js_wasm.go":     {Data: []byte("//go:build feature\n\npackage api")},
		"_script/a_linux_amd64.go": {Data: []byte("invalid")},
		"_script/forced.go":        {Data: []byte("//go:build ignore\n\npackage api")},
		"adapters.go":              {Data: []byte("invalid")},
		"runtime/adapters.go":      {Data: []byte("package runtime\nimport \"C\"")},
		"runtime/custom.go":        {Data: []byte("//go:build ignore\n\npackage runtime; func Get() int")},
	}, make(map[string]int)}
	var m manifest
	check := func(args, scripts, adapters []string, reads map[string]int) {
		t.Helper()
		clear(root.reads)
		if err := m.planExtension(exports, path, root, args, true); err != nil {
			t.Fatal(err)
		}
		g := m.Bindings[0]
		if !slices.Equal(g.Sources, scripts) || !slices.Equal(g.Adapters, adapters) || !maps.Equal(root.reads, reads) {
			t.Fatalf("scripts %v, adapters %v, reads %v", g.Sources, g.Adapters, root.reads)
		}
	}
	check(nil, []string{"_script/a_js_wasm.go"}, nil, map[string]int{
		"_script/a_js_wasm.go": 1, "_script/a_linux_amd64.go": 1,
		"_script/forced.go": 1, "runtime/adapters.go": 1,
	})
	check([]string{"_script/forced.go", "custom.go"}, []string{"_script/forced.go"}, []string{"runtime/custom.go"},
		map[string]int{"_script/forced.go": 1, "runtime/custom.go": 1})
	clear(root.reads)
	if err := m.planExtension(exports, path, root, []string{"custom.go", "runtime/custom.go"}, true); err == nil || root.reads["runtime/custom.go"] != 1 {
		t.Fatalf("duplicate adapter: %v, reads %v", err, root.reads)
	}
	if err := m.planExtension(exports, path, root, []string{"missing.go"}, true); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("explicit missing adapter: %v", err)
	}
}

func TestManifestSourcePath(t *testing.T) {
	const path = "example.org/front"
	index := testIndex(xgofront.Packages{path: checkPackage(t, path, "package front", nil)})
	index.Dirs[path] = fstest.MapFS{"child/shared.go": {Data: []byte("package front; func Shared() {}")}}
	m := newManifest("host",
		packageBindings{Path: path, SourceFiles: []string{"child/shared.go"}},
	)
	if _, err := newGenerator().generateBindings(m, index, nil); err == nil || !strings.Contains(err.Error(), "invalid package source file") {
		t.Fatalf("nested package source without discovery: %v", err)
	}
}

func TestIncompleteDeclarationIndex(t *testing.T) {
	files := fstest.MapFS{"api.go": {Data: []byte("package test; func Visible() {}")}}
	exports := packageExports("test", files, "api.go", "unavailable.go")
	index := exports.declarations("test")
	if index.funcs["Visible"].FuncDecl == nil || index.predeclared("nil") || index.predeclared("recover") {
		t.Fatal("partial declarations cannot prove builtin identity")
	}
}
