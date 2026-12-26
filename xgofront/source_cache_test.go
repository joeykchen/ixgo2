package xgofront

import (
	"fmt"
	"go/token"
	"go/types"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSourceSyntaxReuse(t *testing.T) {
	const app = "example/app"
	const lib = "example/lib"
	const api = `package app
import "example/lib"
const Answer = lib.N
`
	sources := map[string]map[string]string{
		app: {"api.go": api, "type.go": "package app; type Item struct{}"},
		lib: {"lib.go": "package lib; const N=1"},
	}
	var patch map[string]string
	cfg := Config{GoSources: func(path string) (map[string]string, map[string]string) {
		if path == lib {
			return sources[path], patch
		}
		return sources[path], nil
	}}
	var cache ExportCache
	var prev *types.Package
	run := func(value int) {
		t.Helper()
		entry := map[string][]byte{"main.xgo": fmt.Appendf(nil, "echo %d", value)}
		err := cache.WithAST(cfg, entry, func(src *Source) error {
			src.Fset.Iterate(func(f *token.File) bool {
				if strings.HasPrefix(f.Name(), "example/") {
					t.Fatalf("unrequested file survived: %s", f.Name())
				}
				return true
			})
			p, err := src.Imports.Import(app)
			if err != nil {
				return err
			}
			if prev == p {
				t.Fatal("shared mutable source package")
			}
			prev = p
			got := p.Scope().Lookup("Answer").(*types.Const)
			if got.Val().ExactString() != fmt.Sprint(value) {
				t.Fatalf("got %s, want %d", got.Val(), value)
			}
			if pos := src.Fset.Position(got.Pos()); pos.Filename != "example/app/api.go" || pos.Line != 3 {
				t.Fatal(pos)
			}
			src.Dependencies[app].Files["api.go"] = "edited by caller"
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	run(1)
	first := cache.graph.sources[app]
	run(1)
	sources[lib]["lib.go"] = "package lib; const N=200"
	run(200)
	sources[lib]["lib.go"] = "package lib; const Base=200"
	patch = map[string]string{"edit.go": `package lib; import base "example/lib"; const N=base.Base-158`}
	run(42)
	patch["edit.go"] = "package lib; const N=1234"
	run(1234)
	patch = nil
	sources[lib]["lib.go"] = "package lib; const N=200"
	run(200)
	if first == nil || first != cache.graph.sources[app] || len(cache.graph.sources) != 2 {
		t.Fatal("lost unchanged syntax or retained a removed patch")
	}
	sources[app]["api.go"] = api + "const More = Answer+1"
	run(200)
	if cache.graph.sources[app] == first {
		t.Fatal("reused edited source")
	}
	if err := cache.WithAST(cfg, map[string][]byte{"main.xgo": []byte("echo 1")}, func(*Source) error { return nil }); err != nil || len(cache.graph.sources) != 0 {
		t.Fatalf("retained unused dependency: %v", err)
	}
}

func TestSourceSyntaxSelection(t *testing.T) {
	const path = "example/lib"
	dir := fstest.MapFS{
		"plus.go":  {Data: []byte("//go:build plus\n\npackage lib; const N=2")},
		"plain.go": {Data: []byte("//go:build !plus\n\npackage lib; const N=1")},
	}
	cfg := Config{SourceDirs: map[string]fs.FS{path: dir}}
	entry := map[string][]byte{"main.xgo": []byte("echo 1")}
	var cache ExportCache
	run := func(want string) *sourceSnapshot {
		t.Helper()
		if err := cache.WithAST(cfg, entry, func(src *Source) error {
			p, err := src.Imports.Import(path)
			if err != nil {
				return err
			}
			if got := p.Scope().Lookup("N").(*types.Const).Val().ExactString(); got != want {
				t.Fatalf("got %v, want %s", got, want)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return cache.graph.sources[path]
	}
	first := run("1")
	if first == nil || run("1") != first {
		t.Fatal("unchanged Go file was reparsed")
	}
	cfg.BuildTags = []string{"plus"}
	if run("2") == first {
		t.Fatal("ignored build tag")
	}
	cfg.Target = Target{GOOS: "js", GOARCH: "wasm"}
	second := run("2")
	cfg.Target = Target{GOOS: "linux", GOARCH: "amd64"}
	if run("2") == second {
		t.Fatal("shared syntax across target graphs")
	}
	dir["extra.xgo"] = &fstest.MapFile{Data: []byte("package lib\nfunc Read() int { return N }")}
	if run("2") != nil {
		t.Fatal("retained mixed Go/XGo syntax")
	}
}
