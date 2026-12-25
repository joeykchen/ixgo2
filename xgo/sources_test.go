package xgo_test

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestSourcePackagePrecedence(t *testing.T) {
	const path = "test.org/lib"
	const script = `import "test.org/lib"
func Run() int { var v [lib.X]int; return 10*lib.X+len(v) }`
	files := map[string][]byte{"main.xgo": []byte(script)}
	old := fstest.MapFS{"lib.go": {Data: []byte("package lib; const X=1")}}
	lib := ixgo2.SourcePackage{"lib.go": "package lib; const X=2"}
	h := xgo.Host{
		Bindings: ixgo2.Bindings{path: lib},
		Frontend: xgofront.Config{SourceDirs: map[string]fs.FS{path: old}},
	}
	check := func(p *ixgo2.Program, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		q, err := h.LoadBytecode(ixgotest.Marshal(t, p))
		if err != nil {
			t.Fatal(err)
		}
		for _, program := range []*ixgo2.Program{p, q} {
			f, err := ixgotest.New(t, program).Bind("Run")
			if err != nil {
				t.Fatal(err)
			}
			if got, err := f.Call(); err != nil || got.Int() != 22 {
				t.Fatalf("Run = %v, %v; want 22", got, err)
			}
		}
	}
	check(h.Compile(files))
	cfg, err := h.FrontendConfig()
	if err != nil {
		t.Fatal(err)
	}
	tree, err := cfg.AST(files)
	if err != nil {
		t.Fatal(err)
	}
	check(h.CompileAST(tree))
	stale, err := h.Frontend.AST(files)
	if err != nil {
		t.Fatal(err)
	}
	checkConflict := func(src *xgofront.Source) {
		t.Helper()
		if _, err := h.CompileAST(src); err == nil || !strings.Contains(err.Error(), path) ||
			!strings.Contains(err.Error(), "SourcePackage") || !strings.Contains(err.Error(), "lib.go") {
			t.Fatalf("source conflict: %v", err)
		}
	}
	checkConflict(stale)
	h.Frontend.SourceDirs = nil
	check(h.Compile(files))
	root := fstest.MapFS{
		"main.xgo":   {Data: files["main.xgo"]},
		"go.mod":     {Data: []byte("module test.org")},
		"lib/lib.go": {Data: []byte("invalid")},
	}
	check(h.CompileFS(root))
	lib["lib.go"] = "package lib; const X=3"
	checkConflict(tree)
}
