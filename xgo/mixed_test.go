package xgo_test

import (
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestMixedEntry(t *testing.T) {
	root := fstest.MapFS{
		"go.mod":         {Data: []byte("module example.test/app\ngo 1.26\n")},
		"lib/lib.go":     {Data: []byte("package lib; const N = 41")},
		"a.go":           {Data: []byte("package main\nimport \"example.test/app/lib\"\nvar order int\nfunc init(){order=1}\nfunc result() int {return inc(lib.N)}")},
		"b.go":           {Data: []byte("package main; func init(){ order = order*10 + 2 }")},
		"broken_test.go": {Data: []byte("invalid")},
		"other.go":       {Data: []byte("//go:build ignore\n\ninvalid")},
		"main.xgo":       {Data: []byte("func inc(n int) int {return n+1}\nfunc init(){order=order*10+3}\nif order != 123 || result() != 42 {panic(order)}")},
	}
	cfg := xgofront.Config{}
	mod, err := cfg.ParseModule(root)
	if err != nil {
		t.Fatal(err)
	}
	src, err := mod.AST()
	if err != nil {
		t.Fatal(err)
	}
	if len(src.Files()) != 3 || src.Files()[2] != src.File || len(src.Dependencies["example.test/app/lib"].Files) != 1 {
		t.Fatalf("missing mixed entry files or dependencies: %d, %v", len(src.Files()), src.Dependencies)
	}
	if _, _, err := src.Check(); err != nil {
		t.Fatal(err)
	}
	h := xgo.Host{}
	p, err := h.CompileAST(src)
	if err != nil {
		t.Fatal(err)
	}
	run(t, p)
	run(t, ixgotest.Rebind(t, p, nil))
	checkMain(t)(h.CompileFS(root))
}

func TestMixedEntrySelection(t *testing.T) {
	files := map[string][]byte{
		"main.xgo":         []byte("if result()!=42 {panic(\"bad selection\")}"),
		"a_js_wasm.go":     []byte("//go:build custom && enabled\n\npackage main;func result() int{return 42}"),
		"a_linux_amd64.go": []byte("invalid"),
		"_private.go":      []byte("invalid"),
		"a_test.go":        []byte("invalid"),
		"xgo_autogen.go":   []byte("invalid"),
		"other/broken.go":  []byte("invalid"),
	}
	var h xgo.Host
	h.Frontend.BuildTags = []string{"custom"}
	h.Options.BuildTags = []string{"enabled"}
	h.Options.Target = xgofront.Target{GOOS: "js", GOARCH: "wasm"}
	checkMain(t)(h.Compile(files))
	root := fstest.MapFS{}
	for name, data := range files {
		root[name] = &fstest.MapFile{Data: data}
	}
	checkMain(t)(h.CompileFS(root))
	selected, err := h.ReadFiles(root)
	if err != nil || len(selected) != 2 {
		t.Fatal(selected, err)
	}
	match, err := h.SourceMatcher(files)
	if err != nil || !match(selected) {
		t.Fatal("matcher selected different entry files", err)
	}
	files["a_js_wasm.go"] = []byte("//go:build custom && enabled\n\npackage main;func result() int{return 41}")
	if match(files) {
		t.Fatal("missed Go edit")
	}
	h.Frontend.Target = xgofront.Target{GOOS: "linux", GOARCH: "amd64"}
	if _, err := h.ReadFiles(root); err == nil {
		t.Fatal("ReadFiles accepted conflicting targets")
	}
	if _, err := h.SourceMatcher(files); err == nil {
		t.Fatal("SourceMatcher accepted conflicting targets")
	}
}

func TestClassEmbed(t *testing.T) {
	h, _ := workflow(t)
	var got string
	h.Bindings["record"] = func(s string) { got += s }
	root := fstest.MapFS{
		"main.flow": {Data: []byte("import _ \"embed\"\n//go:embed a.txt\nvar message string\nrecord message")},
		"A.job":     {Data: []byte("import _ \"embed\"\nvar (\n//go:embed b.txt\nmessage []byte\n)\nrecord string(message)")},
		"a.txt":     {Data: []byte("A")},
		"b.txt":     {Data: []byte("B")},
	}
	p, err := h.CompileFS(root)
	if err != nil {
		t.Fatal(err)
	}
	run(t, p)
	run(t, ixgotest.Rebind(t, p, h.Bindings))
	if got != "ABAB" {
		t.Fatal(got)
	}
}

func TestInvalidClassEmbed(t *testing.T) {
	h, _ := workflow(t)
	for _, script := range []string{
		"//go:embed a.txt\nvar message string",
		"import _ \"embed\"\n//go:embed a.txt\nvar a,b string",
		"import _ \"embed\"\n//go:embed a.txt\nvar a string = \"override\"",
	} {
		if _, err := h.Compile(map[string][]byte{"main.flow": []byte(script)}); err == nil {
			t.Errorf("accepted invalid class field: %s", script)
		}
	}
}
