package xgofront_test

import (
	"bytes"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
)

func moduleFiles() fstest.MapFS {
	return fstest.MapFS{
		"go.mod": {Data: []byte("module example.test/app\n")},
		"main.xgo": {Data: []byte(`import ("example.test/app/helper";"example.test/app/value")
echo helper.Double(value.New(21))
`)},
		"value/lib.xgo": {Data: []byte(`package value
type Value struct { N int }
func New(n int) Value {return Value{N:n}}`)},
		"helper/lib.go": {Data: []byte(`package helper
import "example.test/app/value"
func Double(v value.Value) int {return times(v.N, 2)}`)},
		"helper/more.go": {Data: []byte(`package helper
func times(a,b int) int{return a*b}`)},
		"helper/no.go":         {Data: []byte("//go:build ignore\n\ninvalid")},
		"helper/extra_test.go": {Data: []byte("invalid")},
		"helper/link.go":       {Mode: fs.ModeSymlink},
		"unused/broken.xgo":    {Data: []byte("invalid")},
	}
}

func TestParseModule(t *testing.T) {
	root := moduleFiles()
	cfg := xgofront.Config{Package: "main"}
	mod, err := cfg.ParseModule(root)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := mod.AST()
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Dependencies) != 2 || len(tree.Dependencies["example.test/app/helper"].Files) != 2 {
		t.Fatal(tree.Dependencies)
	}
	out := new(bytes.Buffer)
	bindings := ixgo2.PrintBindings(out)
	for path := range tree.Dependencies {
		pkg, err := tree.Imports.Import(path)
		if err != nil || !pkg.Complete() || pkg.Path() != path {
			t.Fatal(path, pkg, err)
		}
		if again, err := tree.Imports.Import(path); err != nil || again != pkg {
			t.Fatal("inconsistent package", path, err)
		}
	}
	prog, err := (xgo.Host{Bindings: bindings}).CompileAST(tree)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := prog.New()
	if err != nil {
		t.Fatal(err)
	}
	main, err := inst.Bind("main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = main.Call(); err != nil || out.String() != "42\n" {
		t.Fatal(err, out.String())
	}
	const late = "example.test/app/late"
	if _, err := tree.Imports.Import(late); err == nil {
		t.Fatal("missing package accepted")
	}
	root["late/new.go"] = &fstest.MapFile{Data: []byte("package late")}
	if p, err := tree.Imports.Import(late); err != nil || p.Name() != "late" {
		t.Fatal("failed import cached", p, err)
	}
	if _, err = cfg.ParseFS(root); err == nil {
		t.Fatal("module leaked into ordinary build")
	}
}

func TestParseModuleErrors(t *testing.T) {
	cfg := xgofront.Config{}
	for _, tc := range []struct{ file, src, reason string }{
		{"go.mod", "go 1.26", "module path"},
		{"go.mod", "", "go.mod"},
		{"main.xgo", `import "example.test/app/missing"; echo missing.Value`, "missing"},
		{"main.xgo", `import "example.test/app"; echo app.Value`, "cycle"},
		{"value/lib.xgo", `package value; import "example.test/app/helper"; func New(n int) int {return helper.Double(n)}`, "cycle"},
		{"helper/more.go", "package helper; invalid", "more.go"},
		{"helper/helper.xgo", "package other", "package other"},
		{"helper/helper.xgo", "package helper; func times(a,b int) int{return 0}", "times"},
		{"main.go", "package other", "differs from XGo package"},
	} {
		root := moduleFiles()
		if tc.src == "" {
			delete(root, tc.file)
		} else {
			root[tc.file] = &fstest.MapFile{Data: []byte(tc.src)}
		}
		if p, err := cfg.ParseModule(root); p != nil || err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%s: %v %v", tc.file, p, err)
		}
	}
}

func TestSourceDirs(t *testing.T) {
	const helper = "example.test/app/helper"
	const value = "example.test/app/value"
	root := moduleFiles()
	dirs := map[string]fs.FS{}
	for _, name := range []string{"helper", "value", "unused"} {
		dir, err := fs.Sub(root, name)
		if err != nil {
			t.Fatal(err)
		}
		dirs["example.test/app/"+name] = dir
	}
	cfg := xgofront.Config{SourceDirs: dirs}
	files := map[string][]byte{"main.xgo": root["main.xgo"].Data}
	src, err := cfg.AST(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(src.Dependencies) != 2 || len(src.Dependencies[helper].Files) != 2 || src.Dependencies[value].Files["generated.go"] == "" {
		t.Fatal(src.Dependencies)
	}
	// Source snapshots are private to their compilation. A subsequent build
	// may use the same import paths with different files.
	root["helper/more.go"].Data = []byte("package helper; func times(a,b int) int{return a+b}")
	next, err := cfg.ParseFS(root)
	if err != nil {
		t.Fatal(err)
	}
	other, err := next.AST()
	if err != nil {
		t.Fatal(err)
	}
	for tree, want := range map[*xgofront.Source]string{src: "42\n", other: "23\n"} {
		bindings := ixgo2.Bindings{}
		for name, dep := range tree.Dependencies {
			bindings[name] = ixgo2.SourcePackage(dep.Files)
		}
		runAST(t, tree, bindings, want)
	}
	// Explicit directories shadow module files. Invalid overrides should
	// report the error rather than silently compile a different package.
	dirs[value] = fstest.MapFS{"cycle.go": {Data: []byte(`package value; import _ "example.test/app/helper"`)}}
	if p, err := cfg.ParseModule(root); p != nil || err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatal(p, err)
	}
	dirs[value] = nil
	if p, err := cfg.ParseModule(root); p != nil || err == nil || !strings.Contains(err.Error(), value) {
		t.Fatal(p, err)
	}
}

func TestModuleFileSelection(t *testing.T) {
	root := moduleFiles()
	root["cgo.go"] = &fstest.MapFile{Data: []byte("package main\nimport \"C\"\ninvalid body")}
	root["helper/cgo.go"] = &fstest.MapFile{Data: []byte("package helper\nimport \"C\"\ninvalid body")}
	cfg := xgofront.Config{}
	if _, err := cfg.ParseModule(root); err != nil {
		t.Fatal(err)
	}
	files, err := cfg.ReadFiles(root)
	if err != nil || len(files) != 1 || files["main.xgo"] == nil {
		t.Fatalf("ReadFiles: %v, %v", files, err)
	}
	match, err := cfg.SourceMatcher(files)
	if err != nil {
		t.Fatal(err)
	}
	files["cgo.go"] = root["cgo.go"].Data
	if !match(files) {
		t.Fatal("ignored cgo file invalidated snapshot")
	}
	files["cgo.go"] = []byte("package main")
	if match(files) {
		t.Fatal("missed new Go source")
	}
	root["helper/go.mod"] = &fstest.MapFile{Data: []byte("module other.test")}
	if _, err := cfg.ParseModule(root); err == nil || !strings.Contains(err.Error(), "example.test/app/helper") {
		t.Fatalf("import across module: %v", err)
	}
}
