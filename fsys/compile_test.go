package fsys

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func source(text string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(text)} }

func TestModuleAndExternalPackages(t *testing.T) {
	files := fstest.MapFS{
		"go.mod": source("module example.test\ngo 1.26\n"),
		"main.go": source(`package main
import local "example.test/lib"
import other "external.test/lib"
func Result() string { return local.Text+other.Text }`),
		"lib/value.go":      source("package lib\nconst Text = \"local\""),
		"lib/value_test.go": source("invalid"),
	}
	calls := 0
	opt := compiler.Options{UseModuleVersion: true, ImportSource: func(path string) (ixgo2.SourcePackage, fs.FS, error) {
		calls++
		if path != "external.test/lib" {
			t.Fatalf("unexpected fallback for %q", path)
		}
		return ixgo2.SourcePackage{"value.go": `package lib; const Text = "external"`}, nil, nil
	}}
	p, err := CompileWithOptions(files, nil, opt)
	if err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	checkReloadedResult(t, p, "localexternal")
}

func checkResult(t *testing.T, p *ixgo2.Program, want string) {
	t.Helper()
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	f, err := i.Bind("Result")
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.Call()
	if err != nil || got.Interface() != want {
		t.Fatalf("got %v, %v, want %q", got, err, want)
	}
}

func checkReloadedResult(t *testing.T, p *ixgo2.Program, want string) {
	t.Helper()
	checkResult(t, p, want)
	blob, err := ixgo2.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	cached, err := ixgo2.LoadBytecode(blob)
	if err != nil {
		t.Fatal(err)
	}
	checkResult(t, cached, want)
}

func TestModule(t *testing.T) {
	files := fstest.MapFS{
		"go.mod": source("module example.org/app"),
		"app.go": source(`package main
import "example.org/app/a"
import _ "embed"
//go:embed text
var prefix string
func Result() string { return prefix+a.Text() }`),
		"text":       source("top"),
		"ignored.go": source("//go:build ignore\n\nbroken"),
		"a/a.go": source(`package a
import "example.org/app/deep/b"
func Text() string { return b.Text }`),
		"deep/b/b.go": source(`package b
import _ "embed"
//go:embed text
var Text string`),
		"deep/b/text":      source("sub"),
		"a/_skip.go":       source("broken"),
		"a/.skip.go":       source("broken"),
		"a/skip_test.go":   source("broken"),
		"a/link.go":        {Mode: fs.ModeSymlink, Data: []byte("unused.go")},
		"unused/unused.go": source("broken"),
	}
	p, err := Compile(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	clear(files)
	checkReloadedResult(t, p, "topsub")
}

func TestImportOrder(t *testing.T) {
	files := fstest.MapFS{
		"go.mod": source("module app"),
		"app.go": source(`package main
import "app/a"
import "apple/b"
func Result() string{return a.Text+b.Text}`),
		"a/a.go": source("broken"),
	}
	host := ixgo2.Bindings{"app/a": ixgo2.SourcePackage{"a.go": `package a; const Text = "override"`}}
	calls := 0
	opt := compiler.Options{ImportSource: func(path string) (ixgo2.SourcePackage, fs.FS, error) {
		calls++
		if path != "apple/b" {
			t.Fatalf("unexpected import %q", path)
		}
		return ixgo2.SourcePackage{"b.go": `package b; const Text="external"`}, nil, nil
	}}
	p, err := CompileWithOptions(files, host, opt)
	if err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	checkResult(t, p, "overrideexternal")
}

func TestEmptySourceOverridesModule(t *testing.T) {
	files := fstest.MapFS{
		"go.mod":     source("module app"),
		"main.go":    source(`package main; import _ "app/lib"`),
		"lib/lib.go": source("package lib"),
	}
	for _, src := range []ixgo2.SourcePackage{nil, {}} {
		_, err := Compile(files, ixgo2.Bindings{"app/lib": src})
		if err == nil || !strings.Contains(err.Error(), `no Go files in package "app/lib"`) {
			t.Fatalf("empty source %v fell through to the module or failed unexpectedly: %v", src, err)
		}
	}
}

// A filesystem without a module only supplies the entry package. It must
// not replace the caller's module loader or its per-package embed root.
func TestEntryOnlyModuleLoader(t *testing.T) {
	files := fstest.MapFS{
		"main.go": source(`package main
import "app/lib"
func Result() string { return lib.Text }`),
		"lib/lib.go": source("invalid"),
		"label":      source("entry"),
	}
	opt := compiler.Options{}.WithModule("app", "go1.26", func(name string) (ixgo2.SourcePackage, fs.FS, error) {
		if name != "app/lib" {
			t.Fatalf("unexpected module import %q", name)
		}
		return ixgo2.SourcePackage{"lib.go": `package lib
import _ "embed"
//go:embed label
var Text string`}, fstest.MapFS{"label": source("import")}, nil
	})
	p, err := CompileWithOptions(files, nil, opt)
	if err != nil {
		t.Fatal(err)
	}
	checkReloadedResult(t, p, "import")
}

func TestModuleErrors(t *testing.T) {
	if _, err := Compile(nil, nil); !errors.Is(err, fs.ErrInvalid) {
		t.Fatal(err)
	}
	files := fstest.MapFS{"go.mod": source("module app"), "a/a.go": source(`package a; import _ "app/b"`), "b/b.go": source(`package b; import _ "app/a"`)}
	for _, path := range []string{"app", "app/a", "app/../b", "app/missing"} {
		files["main.go"] = source(`package main; import _ "` + path + `"`)
		if _, err := Compile(files, nil); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
	files["main.go"] = source(`package main; func Result() string { return "ok" }`)
	files["go.mod"] = source("module ..")
	if _, err := Compile(files, nil); err == nil {
		t.Fatal("invalid module path")
	}
	delete(files, "go.mod")
	p, err := Compile(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkResult(t, p, "ok")
}
