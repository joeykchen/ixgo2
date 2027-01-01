package xgofront_test

import (
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/goplus/mod/modfile"
	"github.com/goplus/xgo/parser"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestParseFS(t *testing.T) {
	c := xgofront.Config{}
	dir := fstest.MapFS{
		"a.xgo":   {Data: []byte("package p\nfunc A() int { return B() }")},
		"b.xgo":   {Data: []byte("package p\nfunc B() int { return 3 }")},
		"bad.xgo": {Data: []byte("???")},
		"ln.xgo":  {Mode: fs.ModeSymlink, Data: []byte("a.xgo")},
		"sub.xgo": {Mode: fs.ModeDir},
		"x.json":  {}, "a_test.xgo": {},
	}
	if p, err := c.ParseFS(dir, "b.xgo", "a.xgo", "a.xgo"); err != nil || p.MainPkg() == nil {
		t.Fatal(err)
	}
	if p, err := c.ParseFS(dir); err == nil || p != nil {
		t.Fatal("bad.xgo accepted")
	}
	for _, name := range []string{"sub.xgo", "ln.xgo", "../x.xgo", "a_test.xgo", "x.json", "bad.xgo", ""} {
		if p, err := c.ParseFS(dir, "b.xgo", name); err == nil || p != nil {
			t.Errorf("%q accepted", name)
		}
	}
	if p, err := c.ParseFS(dir, "b.xgo", "missing.xgo"); p != nil || !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(p, err)
	}
	if p, err := c.ParseFS(nil); p != nil || !errors.Is(err, fs.ErrInvalid) {
		t.Fatal(p, err)
	}
	if _, err := c.ReadFiles(nil); !errors.Is(err, fs.ErrInvalid) {
		t.Fatal(err)
	}
}

func TestReadFilesEmpty(t *testing.T) {
	for _, dir := range []fstest.MapFS{{}, {
		"xgo_autogen.go": {Data: []byte("invalid")},
		"off.go":         {Data: []byte("//go:build ignore\n\ninvalid")},
		"ln.go":          {Mode: fs.ModeSymlink, Data: []byte("off.go")},
		"sub.go":         {Mode: fs.ModeDir},
	}} {
		files, err := (xgofront.Config{}).ReadFiles(dir)
		if err != nil || files == nil || len(files) != 0 {
			t.Fatalf("expected an empty map, got %#v, %v", files, err)
		}
	}
}

type countingFS struct {
	fstest.MapFS
	reads map[string]int
}

func (d countingFS) ReadFile(name string) ([]byte, error) {
	d.reads[name]++
	return d.MapFS.ReadFile(name)
}

func TestExplicitGoFiles(t *testing.T) {
	dir := countingFS{fstest.MapFS{
		"a.xgo":          {Data: []byte("package p\nfunc A() int { return B }")},
		"on.go":          {Data: []byte("//go:build feature\n\npackage p\nconst B = 1")},
		"off.go":         {Data: []byte("//go:build !feature\n\ninvalid")},
		"xgo_autogen.go": {},
		"bad_test.go":    {},
		"ln.go":          {Mode: fs.ModeSymlink, Data: []byte("on.go")},
	}, make(map[string]int)}
	c := xgofront.Config{BuildTags: []string{"feature"}}
	if _, err := c.ParseFS(dir, "a.xgo", "on.go", "off.go", "off.go", "on.go"); err != nil {
		t.Fatal(err)
	}
	if len(dir.reads) != 3 || dir.reads["on.go"] != 1 || dir.reads["off.go"] != 1 {
		t.Fatalf("unexpected reads: %v", dir.reads)
	}
	for name, want := range map[string]error{
		"xgo_autogen.go": parser.ErrUnknownFileKind,
		"bad_test.go":    parser.ErrUnknownFileKind,
		"ln.go":          fs.ErrInvalid,
	} {
		if _, err := c.ParseFS(dir, "a.xgo", "on.go", name); !errors.Is(err, want) {
			t.Errorf("%s: got %v, want %v", name, err, want)
		}
	}
}

func TestSourceMatcher(t *testing.T) {
	c := xgofront.Config{GoxMod: []byte("xgo 1.8.0\nproject main.plan Plan example.org/jobs\nclass *.task Work\n")}
	files := map[string][]byte{"main.plan": []byte("first"), "Batch.task": nil}
	match, err := c.SourceMatcher(files)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"readme.txt", ".hidden.task", "other_test.task", "Job_contest.gox", "sub/more.task", "art.png"} {
		files[name] = []byte("ignored")
	}
	if !match(files) {
		t.Fatal("non-source edits invalidated package")
	}
	for _, name := range []string{"more.xgo", "more.gop", "more.gox", "Job_test_flow.gox", "More.task"} {
		files[name] = nil
		if match(files) {
			t.Errorf("missed added %s", name)
		}
		delete(files, name)
	}
	delete(files, "Batch.task")
	if match(files) {
		t.Fatal("missed empty work file removal")
	}
	for _, body := range []string{"", "new"} {
		files["Invoice.task"] = []byte(body)
		if match(files) {
			t.Errorf("missed replacement of an empty work file with Invoice.task (%q)", body)
		}
	}
	delete(files, "Invoice.task")
	files["Batch.task"] = []byte{}
	files["main.plan"][0] = 'x'
	if match(files) {
		t.Fatal("missed in-place edit")
	}
}

func TestSourceMatcherWithClassImports(t *testing.T) {
	cfg := xgofront.Config{GoxMod: read(t, "workflow/gox.mod")}
	if err := cfg.AddClassImports("main.flow", modfile.Import{Name: "text", Path: "fmt"}); err != nil {
		t.Fatal(err)
	}
	match, err := cfg.SourceMatcher(nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, ignored := range map[string]bool{"main.flow": false, "Double.job": false, "logo.png": true, "notes.txt": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if match(map[string][]byte{name: nil}) != ignored {
				t.Fatal("unexpected file selection")
			}
		})
	}
}

func TestTrackSources(t *testing.T) {
	files := map[string][]byte{"main.xgo": []byte("println 42"), "a.go": []byte("package main;const n=1")}
	c := xgofront.Config{GoxMod: read(t, "workflow/gox.mod")}
	if err := c.AddClassImports("main.flow", modfile.Import{Name: "text", Path: "fmt"}); err != nil {
		t.Fatal(err)
	}
	var cache xgofront.ExportCache
	var match func(map[string][]byte) bool
	for _, tracked := range []bool{false, true, false} {
		c.TrackSources = tracked
		err := cache.WithAST(c, files, func(src *xgofront.Source) error {
			if (src.Matches != nil) != tracked {
				t.Fatalf("track %t, got matcher %t", tracked, src.Matches != nil)
			}
			if tracked {
				match = src.Matches
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]bool{"main.flow": false, "More.job": false, "logo.png": true, "unused_test.xgo": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			input := map[string][]byte{"main.xgo": files["main.xgo"], "a.go": files["a.go"], name: nil}
			if match(input) != want {
				t.Error("unexpected match after cache reuse")
			}
		})
	}
}

func TestSourceMatcherLookup(t *testing.T) {
	calls := 0
	cfg := xgofront.Config{LookupClass: func(ext string) (*modfile.Project, bool) {
		switch ext {
		case ".bad":
			panic("broken resolver")
		case ".task":
			return &modfile.Project{Ext: ext}, true
		}
		calls++
		return nil, ext == ".nil"
	}}
	match, err := cfg.SourceMatcher(nil)
	if err != nil {
		t.Fatal(err)
	}
	assets := map[string][]byte{"logo.png": nil, "empty.nil": nil}
	if !match(assets) || !match(assets) || calls != 4 {
		t.Fatalf("expected fresh lookups on each edit, got %d", calls)
	}
	if match(map[string][]byte{"Worker.task": nil}) {
		t.Fatal("missed added class")
	}
	bad := map[string][]byte{"asset.bad": nil}
	if match(bad) {
		t.Fatal("snapshot reused after a lookup panic")
	}
	if _, err := cfg.SourceMatcher(bad); err == nil {
		t.Fatal("lookup panic must fail snapshot creation")
	}
}
