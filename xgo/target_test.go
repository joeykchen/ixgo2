package xgo_test

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestTarget(t *testing.T) {
	lib := fstest.MapFS{
		"value_js_wasm.go":     {Data: []byte(`package lib; const OS = "js"`)},
		"value_linux_amd64.go": {Data: []byte(`package lib; const OS = "linux"`)},
	}
	files := map[string][]byte{"main.xgo": []byte(`import ("runtime";"test.org/lib")
var array [len(runtime.GOOS)]int
if lib.OS != runtime.GOOS || len(array) != len(lib.OS) { panic("target mismatch") }`)}
	h := xgo.Host{Frontend: xgofront.Config{SourceDirs: map[string]fs.FS{"test.org/lib": lib}}}
	var cache xgofront.ExportCache
	for _, target := range []compiler.Target{{GOOS: "js", GOARCH: "wasm"}, {GOOS: "linux", GOARCH: "amd64"}, {GOOS: "js", GOARCH: "wasm"}} {
		h.Options.Target = target
		cfg, err := h.FrontendConfig()
		if err != nil {
			t.Fatal(err)
		}
		err = cache.WithAST(cfg, files, func(src *xgofront.Source) error {
			checkMain(t)(h.CompileAST(src))
			changed := h
			changed.Options.Target = compiler.Target{GOOS: "linux", GOARCH: "arm64"}
			if _, err := changed.CompileAST(src); err == nil || !strings.Contains(err.Error(), "target") {
				t.Fatalf("accepted inconsistent target: %v", err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestCompileASTTargets(t *testing.T) {
	js := compiler.Target{GOOS: "js", GOARCH: "wasm"}
	linux := compiler.Target{GOOS: "linux", GOARCH: "amd64"}
	cfg := xgofront.Config{Target: js}
	for _, tc := range []struct {
		name   string
		h      xgo.Host
		accept bool
	}{
		{"inherit", xgo.Host{}, true},
		{"match", xgo.Host{Frontend: cfg}, true},
		{"options", xgo.Host{Options: compiler.Options{Target: linux}}, false},
		{"frontend", xgo.Host{Frontend: xgofront.Config{Target: linux}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := cfg.AST(map[string][]byte{"main.xgo": []byte(`import "runtime"
if runtime.GOOS != "js" { panic(runtime.GOOS) }`)})
			if err != nil {
				t.Fatal(err)
			}
			p, err := tc.h.CompileAST(tree)
			if tc.accept {
				checkMain(t)(p, err)
			} else if err == nil || !strings.Contains(err.Error(), "target") {
				t.Fatalf("expected conflicting target, got %v", err)
			}
		})
	}
}
