package xgo_test

import (
	"go/types"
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
			// A host without a target inherits the tree's platform.
			checkMain(t)((xgo.Host{}).CompileAST(src))
			other := compiler.Target{GOOS: "linux", GOARCH: "arm64"}
			for _, changed := range []xgo.Host{
				{Options: compiler.Options{Target: other}},
				{Frontend: xgofront.Config{Target: other}},
			} {
				changed.OnSource = func(*xgofront.Source, *types.Info) error {
					t.Error("incompatible tree reached OnSource")
					return nil
				}
				if _, err := changed.CompileAST(src); err == nil || !strings.Contains(err.Error(), "target") {
					t.Fatalf("accepted inconsistent target: %v", err)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
