package main

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/sourcefs"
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
	if err := m.readHints(&group, exports, exports.GoFiles[path]); err != nil {
		t.Fatal(err)
	}
	clear(files)
	decls := exports.valueDecls(path)
	if len(decls) != 3 || decls["Shared"].FuncDecl != m.inline[path]["shared.go"].Tree.Decls[0] {
		t.Fatal("lost shared syntax or source bytes during value inference")
	}
	m.Bindings = []packageBindings{group}
	if err := m.bindSourceImports(".", exports); err != nil {
		t.Fatal(err)
	}
	if len(m.inline[path]) != 1 {
		t.Fatal("reading definitions granted native files as script source")
	}
}
