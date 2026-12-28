package xgofront

import (
	"errors"
	"fmt"
	"go/types"
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestPerCompilationImports(t *testing.T) {
	const path = "example.test/pkg"
	fail := true
	calls := map[string]int{}
	cfg := Config{Importer: importFunc(func(name string) (*types.Package, error) {
		calls[name]++
		if name != path || fail {
			return nil, fmt.Errorf("unknown %s", name)
		}
		p := types.NewPackage(path, "pkg")
		p.MarkComplete()
		return p, nil
	})}
	var last *types.Package
	for round := 1; round <= 2; round++ {
		fail = true
		if round == 2 {
			cfg.SourceDirs = map[string]fs.FS{"local": fstest.MapFS{
				"lib.go": {Data: []byte(`package local; import _ "example.test/pkg"`)},
			}}
		}
		tree, err := cfg.AST(map[string][]byte{"main.xgo": []byte("echo 42")})
		if err != nil {
			t.Fatal(err)
		}
		imp := tree.Imports
		if p, err := imp.Import(path); err == nil || p != nil {
			t.Fatal(p, err)
		}
		fail = false
		p, err := imp.Import(path)
		if err != nil || p == last || p == nil {
			t.Fatal(p, err)
		}
		last = p
		if round == 2 {
			local, err := imp.Import("local")
			if err != nil || len(local.Imports()) != 1 || local.Imports()[0] != p || len(tree.Dependencies) != 1 {
				t.Fatal("local and host imports must share one package", err)
			}
		}
		for range 3 {
			q, err := imp.Import(path)
			if err != nil || q != p {
				t.Fatal("identity", p, q, err)
			}
			if _, err := imp.Import("fmt"); err != nil {
				t.Fatal(err)
			}
		}
		if calls["fmt"] != round || calls[path] != round*2 {
			t.Fatal(calls)
		}
	}
}

func TestLateImportSnapshot(t *testing.T) {
	dir := fstest.MapFS{
		"on.go":  {Data: []byte("//go:build feature\n\npackage enabled")},
		"off.go": {Data: []byte("//go:build !feature\n\npackage disabled")},
	}
	c := Config{BuildTags: []string{"feature"}, SourceDirs: map[string]fs.FS{"first": dir, "second": dir}}
	files := map[string][]byte{"main.xgo": []byte("echo 42")}
	src, err := c.AST(files)
	if err != nil {
		t.Fatal(err)
	}
	c.BuildTags[0] = "other"
	c.SourceDirs["first"] = fstest.MapFS{"new.go": {Data: []byte("package changed")}}
	next, err := c.AST(files)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		tree       *Source
		path, want string
	}{
		{src, "first", "enabled"}, {src, "second", "enabled"},
		{next, "first", "changed"}, {next, "second", "disabled"},
	} {
		p, err := tt.tree.Imports.Import(tt.path)
		if err != nil || p.Name() != tt.want {
			t.Errorf("%s: got %v, %v, want %s", tt.path, p, err, tt.want)
		}
	}
}

func TestImporterDiagnostics(t *testing.T) {
	rejected := errors.New("host declined this import")
	cfg := Config{Importer: importFunc(func(string) (*types.Package, error) { return nil, rejected })}
	src, err := cfg.AST(map[string][]byte{"main.xgo": []byte("echo 42")})
	if err != nil {
		t.Fatal("failed to fall back to archived fmt", err)
	}
	if _, err := src.Imports.Import("absent"); !errors.Is(err, rejected) || !errors.Is(err, unavailable("absent")) {
		t.Fatalf("missing host or archive failure: %v", err)
	}
}

func TestDependencyPublishedAfterPatch(t *testing.T) {
	const name = "test.org/lib"
	const base = "package lib; const N = 41"
	const fixed = `package lib
import base "test.org/lib"
const Original, Answer = N, base.N+1`
	dir := fstest.MapFS{"lib.go": {Data: []byte(base)}}
	patch := map[string]string{"patch.go": "package lib; const Answer = missing"}
	c := Config{
		SourceDirs: map[string]fs.FS{name: dir},
		GoSources: func(path string) (map[string]string, map[string]string) {
			if path == name {
				return nil, patch
			}
			return nil, nil
		},
	}
	src, err := c.AST(map[string][]byte{"main.xgo": []byte("echo 42")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Imports.Import(name); err == nil {
		t.Fatal("accepted invalid patch")
	}
	if _, ok := src.Dependencies[name]; ok {
		t.Fatal("published an incomplete dependency")
	}
	patch["patch.go"] = fixed
	pkg, err := src.Imports.Import(name)
	if err != nil {
		t.Fatal(err)
	}
	if answer, ok := pkg.Scope().Lookup("Answer").(*types.Const); !ok || answer.Val().ExactString() != "42" {
		t.Fatalf("retried import returned Answer = %v, want 42", answer)
	}
	delete(patch, "patch.go")
	delete(dir, "lib.go")
	dir["a.txt"] = &fstest.MapFile{Data: []byte("asset")}
	dep := src.Dependencies[name]
	if dep.Files["lib.go"] != base || dep.Patch["patch.go"] != fixed || dep.Dir == nil {
		t.Fatalf("inconsistent dependency: %+v", dep)
	}
	if asset, err := fs.ReadFile(dep.Dir, "a.txt"); err != nil || string(asset) != "asset" {
		t.Fatal(string(asset), err)
	}
}
