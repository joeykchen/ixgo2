package fsys

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestCgoFiles(t *testing.T) {
	root := fstest.MapFS{
		"go.mod": source("module app.test"),
		"main.go": source(`package main
import "app.test/lib"
func Result() string {return lib.Value}`),
		"lib/value.go":  source(`package lib; const Value = "C"`),
		"native.go":     source("package main\nimport \"C\"\ninvalid body"),
		"lib/native.go": source("package lib\nimport (\n`C`\n)"),
	}
	p, err := Compile(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkReloadedResult(t, p, "C")
	if _, err := CompileTests(root, nil, compiler.Options{}, nil); err != nil {
		t.Fatal(err)
	}
	root["native_test.go"] = source("package main\nimport \"C\"")
	if _, err := CompileTests(root, nil, compiler.Options{}, nil); err == nil || !strings.Contains(err.Error(), "cgo in test") {
		t.Fatalf("cgo test file: %v", err)
	}
	if _, err := Compile(fstest.MapFS{"native.go": root["native.go"]}, nil); err == nil || !strings.Contains(err.Error(), "no buildable") {
		t.Fatalf("cgo-only package: %v", err)
	}
	delete(root, "lib/value.go")
	if _, err := Compile(root, nil); err == nil || !strings.Contains(err.Error(), "app.test/lib") || !strings.Contains(err.Error(), "no buildable") {
		t.Fatalf("cgo-only local import: %v", err)
	}
}

func TestNestedModule(t *testing.T) {
	root := fstest.MapFS{
		"go.mod": source("module app.test\ngo 1.21\n"),
		"main.go": source(`package main
import "app.test/lib/deep"
func Result() string { return deep.Value() }`),
		"lib/deep/value.go": source(`package deep; func Value() string {return "wrong"}`),
	}
	for _, mod := range []string{"lib/go.mod", "lib/deep/go.mod"} {
		root[mod] = source("module other.test")
		if _, err := Compile(root, nil); err == nil || !strings.Contains(err.Error(), "app.test/lib/deep") {
			t.Fatalf("import through %s: %v", mod, err)
		}
		opt := compiler.Options{UseModuleVersion: true, ImportSource: func(path string) (ixgo2.SourcePackage, fs.FS, error) {
			if path != "app.test/lib/deep" {
				t.Fatalf("unexpected import %q", path)
			}
			return ixgo2.SourcePackage{"other.go": `package deep; func Value() string {for range 1 { return "external" }; return ""}`}, nil, nil
		}}
		p, err := CompileWithOptions(root, nil, opt)
		if err != nil {
			t.Fatal(err)
		}
		checkResult(t, p, "external")
		delete(root, mod)
	}
}

func TestExplicitFilesRemainExplicit(t *testing.T) {
	p, err := compiler.CompileFiles(map[string]string{
		"main.go":   `package main; func Result() string { return value }`,
		"hidden.go": "//go:build cgo\n\npackage main; const value = \"explicit\"",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkResult(t, p, "explicit")
}
