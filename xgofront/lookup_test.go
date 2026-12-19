package xgofront_test

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/goplus/mod/modfile"
	"github.com/goplus/xgo/parser"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestProjectLookup(t *testing.T) {
	mod, err := modfile.Parse("gox.mod", read(t, "workflow/gox.mod"), nil)
	if err != nil {
		t.Fatal(err)
	}
	project := mod.Projects[0]
	calls := make(map[string]int)
	resolve := func(ext string) (*modfile.Project, bool) {
		calls[ext]++
		if ext == project.Ext || ext == project.Works[0].Ext {
			return project, true
		}
		return nil, false
	}
	api := read(t, "pipeline.zip")
	cfg := xgofront.Config{API: api, LookupClass: resolve}
	dir, err := fs.Sub(examples, "testdata/workflow")
	if err != nil {
		t.Fatal(err)
	}
	files, err := cfg.ReadFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	checkLookup := func() {
		t.Helper()
		for _, ext := range []string{project.Ext, project.Works[0].Ext} {
			if calls[ext] != 1 {
				t.Errorf("%s looked up %d times", ext, calls[ext])
			}
		}

		clear(calls)
	}
	clear(calls)
	generate(t, cfg, files, "type Double struct", "new(Workflow).Main()")
	checkLookup()
	if _, err := cfg.ParseFS(dir); err != nil {
		t.Fatal(err)
	}
	checkLookup()
	cfg.LookupClass = func(string) (*modfile.Project, bool) { return nil, false }
	if _, err := cfg.Generate(map[string][]byte{"main.flow": files["main.flow"]}); !errors.Is(err, parser.ErrUnknownFileKind) {
		t.Fatalf("inactive class: %v", err)
	}
	generate(t, cfg, map[string][]byte{"main.xgo": []byte("echo 1")}, "fmt.Println(1)")
	cfg.LookupClass = func(string) (*modfile.Project, bool) { panic("broken resolver") }
	if src, e := cfg.AST(files); src != nil || e == nil || !strings.Contains(e.Error(), "broken resolver") {
		t.Fatal(src, e)
	}
	if found, e := cfg.ReadFiles(fstest.MapFS{"main.flow": {}}); found != nil || e == nil || !strings.Contains(e.Error(), "broken resolver") {
		t.Fatal(found, e)
	}
}
