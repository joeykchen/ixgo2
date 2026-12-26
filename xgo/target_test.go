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

func TestHostFileSelection(t *testing.T) {
	var h xgo.Host
	h.Options.Target = compiler.Target{GOOS: "js", GOARCH: "wasm"}
	h.Options.BuildTags = []string{"enabled"}
	h.Frontend.BuildTags = []string{"custom"}
	root := fstest.MapFS{
		"main.xgo":          {Data: []byte("if answer()!=42 {panic(1)}")},
		"answer_js_wasm.go": {Data: []byte("//go:build enabled && custom\n\npackage main;func answer() int{return 42}")},
		"answer_linux.go":   {Data: []byte("invalid")},
	}
	files, err := h.ReadFiles(root)
	if err != nil || len(files) != 2 {
		t.Fatal(files, err)
	}
	checkMain(t)(h.Compile(files))
	match, err := h.SourceMatcher(files)
	if err != nil || !match(files) {
		t.Fatal(err)
	}
	files["answer_js_wasm.go"] = []byte("//go:build enabled && custom\n\npackage main;func answer() int{return 43}")
	if match(files) {
		t.Fatal("missed edit to tagged file")
	}
	h.Frontend.Target = compiler.Target{GOOS: "linux", GOARCH: "amd64"}
	if _, err := h.ReadFiles(root); err == nil {
		t.Fatal("accepted conflicting targets")
	}
	if _, err := h.SourceMatcher(files); err == nil {
		t.Fatal("accepted conflicting targets")
	}
}
