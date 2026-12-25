package main

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/sourcefs"
)

func packageExports(path string, dir fs.FS, names ...string) exportFiles {
	exports := newExports(sourcefs.Context{})
	exports.dirs[path] = dir
	exports.goFiles[path] = names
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
