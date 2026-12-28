package compiler

import (
	"errors"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"reflect"
	"testing"
	"testing/fstest"

	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/runtime"
)

func TestCompileBindingsSplitSourcesOwnsInputOnFirstSource(t *testing.T) {
	source := runtime.SourcePackage{"pkg.go": "package pkg"}
	hosts := runtime.Bindings{"pkg": source, "host.Value": 1}
	b := compileBindings{hosts: hosts}
	if err := b.splitSources(new(hostabi.BindingTypes)); err != nil {
		t.Fatal(err)
	}
	if _, ok := hosts["pkg"]; !ok {
		t.Fatal("splitSources mutated the caller's bindings")
	}
	if _, ok := b.hosts["pkg"]; ok {
		t.Fatal("source package remains in host bindings")
	}
	if got := b.sources["pkg"]["pkg.go"]; got != "package pkg" {
		t.Fatalf("source package = %q", got)
	}
}

func TestCompileBindingsCollectTypes(t *testing.T) {
	type ID int
	type Row struct{ N int }
	id := reflect.TypeFor[ID]()
	row := runtime.WrappedType[Row](nil, nil)
	hosts := runtime.Bindings{
		"alias.Named": id, "alias.Record": row,
		"source": runtime.SourcePackage{"src.go": "package source"},
		"host.F": func() {},
	}
	b := compileBindings{hosts: hosts}
	var declared hostabi.BindingTypes
	if err := b.splitSources(&declared); err != nil {
		t.Fatal(err)
	}
	if got := declared.Named[id.PkgPath()+"."+id.Name()]; got != id {
		t.Fatal("missing declared type", got)
	}
	if v := declared.Values["alias.Record"]; v == nil || v.Key != "alias.Record" || v.Type != reflect.TypeFor[Row]() {
		t.Fatal("missing adapter", v)
	}
	if len(b.hosts) != 2 || b.hosts["alias.Named"] != id || b.hosts["host.F"] == nil || len(hosts) != 4 || len(b.sources) != 1 {
		t.Fatal("incorrect host selection", b.hosts)
	}
}

func TestCompileBindingsSplitSourcesKeepsNativeOnlyBindings(t *testing.T) {
	hosts := runtime.Bindings{"host.Value": 1}
	b := compileBindings{hosts: hosts}
	if err := b.splitSources(new(hostabi.BindingTypes)); err != nil {
		t.Fatal(err)
	}
	if b.sources != nil {
		t.Fatalf("sources = %#v, want nil", b.sources)
	}
	if b.hosts["host.Value"] != 1 {
		t.Fatalf("native binding = %#v", b.hosts["host.Value"])
	}
}

func TestCompileBindingsRemoveOwnsHostTableLazily(t *testing.T) {
	hosts := runtime.Bindings{"script.Func": 1}
	b := compileBindings{hosts: hosts}
	b.remove("script.Func")
	if _, ok := hosts["script.Func"]; !ok {
		t.Fatal("remove mutated the caller's bindings")
	}
	if b.owned {
		if _, ok := b.hosts["script.Func"]; ok {
			t.Fatal("removed binding remains in owned table")
		}
	} else {
		t.Fatal("remove did not take ownership")
	}
}

func TestSourceLoaderPriority(t *testing.T) {
	const name = "example.org/app/lib"
	files := runtime.SourcePackage{"lib.go": "package lib"}
	root := fstest.MapFS{}
	stop := errors.New("stop")
	for _, tc := range []struct {
		label    string
		files    runtime.SourcePackage
		root     fs.FS
		err      error
		version  string
		fallback bool
	}{
		{"module", files, root, nil, "go1.22", false},
		{"explicit", files, nil, nil, "", false},
		{"miss", nil, root, nil, "", true},
		{"error", nil, nil, stop, "", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			var called bool
			opt := Options{ImportSource: func(string) (runtime.SourcePackage, fs.FS, error) {
				called = true
				return files, nil, nil
			}}.WithModule("example.org/app", "go1.22", func(string) (runtime.SourcePackage, fs.FS, error) {
				return tc.files, tc.root, tc.err
			})
			var b compileBindings
			u, err := b.loadUnit(token.NewFileSet(), name, opt)
			if called != tc.fallback || !errors.Is(err, tc.err) {
				t.Fatalf("fallback %t, error %v", called, err)
			}
			if err == nil && (u.Bindings.goVersion != tc.version || (u.Bindings.assets != nil) != (tc.version != "") || b.sources[name] == nil) {
				t.Fatalf("unexpected bindings %+v, sources %v", u.Bindings, b.sources)
			}
		})
	}
}

func TestSourceLoaderStopsBeforeCallbacks(t *testing.T) {
	unexpected := func(name string) (runtime.SourcePackage, fs.FS, error) {
		t.Fatalf("loader called for %q", name)
		return nil, nil, nil
	}
	opt := Options{ImportSource: unexpected}.WithModule("app", "go1.22", unexpected)
	b := compileBindings{
		sources: map[string]runtime.SourcePackage{"app/nil": nil, "app/empty": {}},
		handles: map[string]map[string]nativeType{"app/handle": {}},
	}
	for _, name := range []string{"app/nil", "app/empty", "unsafe", "app/handle"} {
		var unit unitBindings
		files, found, err := b.source(name, opt, &unit)
		want, explicit := b.sources[name]
		if err != nil || found != explicit || unit.lazy != explicit || (files == nil) != (want == nil) {
			t.Errorf("%s: files %v, found %t, lazy %t, error %v", name, files, found, unit.lazy, err)
		}
	}
}

func TestNativePackageName(t *testing.T) {
	const path = "example.org/ledger/v2"
	bindings := runtime.Bindings{
		path + ".Double":           func(n int) int { return n * 2 },
		"example.org/unit.One":     1,
		"example.org/unused.Value": 0,
		"example.org/data/v3":      runtime.SourcePackage{"data.go": "package data\nconst Base = 20"},
	}
	opt := Options{NativePackageName: func(name string) string {
		switch name {
		case path:
			return "ledger"
		case "example.org/data/v3":
			t.Fatal("source package name already known")
		case "example.org/unused":
			t.Fatal("resolved an unused package with a valid path suffix")
		}
		return ""
	}}
	p, err := opt.CompileFiles(map[string]string{"main.go": `package main
import (
	"example.org/ledger/v2"
	"example.org/unit"
	"example.org/data/v3"
)
func main() { if ledger.Double(data.Base + unit.One) != 42 { panic("wrong binding") } }`}, bindings)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []*runtime.Program{p, relinkHostProgram(t, p, bindings)} {
		if rc, err := code.RunMain(); err != nil || rc != 0 {
			t.Fatal(rc, err)
		}
	}
}

func TestImportedStructTags(t *testing.T) {
	type node struct {
		Next *node
		Name string `json:"label"`
		ID   int
	}
	n := declaredType[node]().typ.(*types.Named)
	s := n.Underlying().(*types.Struct)
	if s.Tag(0) != "" || s.Tag(1) != `json:"label"` || s.Tag(2) != "" || s.Field(0).Type().(*types.Pointer).Elem() != n {
		t.Fatalf("lost recursive identity or field tags in %v", s)
	}
}

func TestImportAliasAndPackagePathHelpers(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "imports.go", `package main
import (
	rt "runtime"
	. "example.org/tools"
	_ "example.org/blank"
)`, 0)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		path, name string
	}{
		{"runtime", "rt"},
		{"example.org/tools", "."},
		{"example.org/blank", "_"},
	}
	for i, want := range cases {
		imp := file.Imports[i]
		if got := importPath(imp); got != want.path || importName(imp) != want.name {
			t.Fatalf("import %d = (%q, %q), want (%q, %q)", i, got, importName(imp), want.path, want.name)
		}
	}
	if got := packageName("example.org/tools"); got != "tools" {
		t.Fatalf("packageName = %q", got)
	}
}

func TestValidateSourceName(t *testing.T) {
	for _, name := range []string{"", scriptPath, "unsafe"} {
		if err := validateSourceName(name); err == nil {
			t.Fatalf("accepted reserved source package %q", name)
		}
	}
	if err := validateSourceName("example.org/tools"); err != nil {
		t.Fatal(err)
	}
}
