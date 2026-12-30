package xgo_test

import (
	"errors"
	"go/types"
	"testing"
	"testing/fstest"

	"github.com/goplus/mod/modfile"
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
		"_scratch.xgo":     []byte("invalid("),
		"_old.gop":         []byte("invalid("),
		"_hidden.gox":      []byte("invalid("),
		"a_test.go":        []byte("invalid"),
		"xgo_autogen.go":   []byte("invalid"),
		"other/broken.go":  []byte("invalid"),
	}
	var h xgo.Host
	h.Frontend.BuildTags = []string{"custom"}
	h.Options.BuildTags = []string{"enabled"}
	h.Options.Target = xgofront.Target{GOOS: "js", GOARCH: "wasm"}
	p, snapshot, err := h.CompileSnapshot(files)
	checkMain(t)(p, err)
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
	if err != nil || !match(selected) || !snapshot(selected) {
		t.Fatal("matcher selected different entry files", err)
	}
	files["a_js_wasm.go"] = []byte("//go:build custom && enabled\n\npackage main;func result() int{return 41}")
	if match(files) || snapshot(files) {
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

func TestCompileSnapshot(t *testing.T) {
	for _, cached := range []bool{false, true} {
		h := xgo.Host{}
		if cached {
			h = h.WithLifecycle(xgo.ClassLifecycle{})
		}
		files := map[string][]byte{"main.xgo": []byte("if number!=1 {panic(number)}"), "a.go": []byte("package main;const number=1")}
		h.OnSource = func(s *xgofront.Source, _ *types.Info) error {
			src := files["a.go"]
			src[len(src)-1] = '2'
			s.Matches = nil // An instrumentation hook cannot replace the compiler's snapshot.
			return nil
		}
		p, match, err := h.CompileSnapshot(files)
		checkMain(t)(p, err)
		if match(files) {
			t.Fatal("snapshot used bytes from after parsing")
		}
		files["a.go"] = []byte("package main;const number=1")
		files["assets/p.png"] = []byte("ignored")
		if !match(files) {
			t.Fatal("restored input missed")
		}
		files["main.xgo"][0] = 'x'
		if match(files) {
			t.Fatal("in-place edit missed")
		}
		files["main.xgo"][0] = 'i'
		fail := errors.New("failed hook")
		h.OnSource = func(*xgofront.Source, *types.Info) error { return fail }
		if p, m, err := h.CompileSnapshot(files); !errors.Is(err, fail) || p != nil || m != nil {
			t.Fatalf("failed edit returned a program or a matcher: %v", err)
		}
		if !match(files) {
			t.Fatal("an earlier snapshot changed after a failed edit")
		}
	}
}

func TestClassSnapshot(t *testing.T) {
	h, project := linkedWorkflow(t)
	calls := map[string]int{}
	h.Frontend.LookupClass = func(ext string) (*modfile.Project, bool) {
		calls[ext]++
		if ext == ".bad" {
			panic("bad class")
		}
		return project, ext == ".flow" || ext == ".job"
	}
	files := map[string][]byte{"main.flow": []byte("var total int"), "One.job": nil, "Two.job": nil}
	_, match, err := h.CompileSnapshot(files)
	if err != nil {
		t.Fatal(err)
	}
	if !match(files) || calls[".flow"] != 1 || calls[".job"] != 1 {
		t.Fatalf("class selection repeated: %v", calls)
	}
	files["image.png"] = nil
	files["_draft.job"] = nil
	if !match(files) || !match(files) || calls[".png"] != 2 || calls[".job"] != 1 {
		t.Fatalf("stale custom lookup: %v", calls)
	}
	files["Three.job"] = nil
	if match(files) {
		t.Error("missed new class")
	}
	delete(files, "Three.job")
	files["invalid.bad"] = nil
	if match(files) {
		t.Error("lookup panic matched")
	}
	delete(files, "invalid.bad")
	delete(files, "One.job")
	if match(files) {
		t.Error("missed deleted class")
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
