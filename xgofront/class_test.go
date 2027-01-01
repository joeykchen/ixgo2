package xgofront_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/goplus/mod/modfile"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestCheckEntry(t *testing.T) {
	for _, tc := range []struct {
		pattern, file string
		ok            bool
	}{
		{"main.flow", "main.flow", true},
		{"main.flow", "Job.flow", false},
		{"main.flow", "main.xgo", true},
		{"main.flow", "main.gop", true},
		{"main_flow.gox", "main_flow.gox", true},
		{"*_flow.gox", "App_flow.gox", true},
		{"*_flow.gox", "App_test_flow.gox", true},
		{"*_contest.gox", "App_contest.gox", false},
		{"*_flow.gox", "_draft_flow.gox", false},
		{"*_flow.gox", "App_work.gox", false},
		{".flow", "App.flow", true},
		{"*.flow", "one_two.flow", true},
		{"*.flow", "_draft.flow", false},
		{"*.flow", "sub/App.flow", false},
		{"*.flow", "App_test.flow", false},
		{"*.flow", ".hidden.flow", false},
		{"*", "README", false},
		{"", "README", false},
		{"*_test.gox", "Job_test.gox", false},
		{"*.flow", "dir\\main.flow", false},
	} {
		err := xgofront.CheckEntry(map[string][]byte{tc.file: nil}, tc.pattern)
		if (err == nil) != tc.ok {
			t.Errorf("%q with %q: %v", tc.pattern, tc.file, err)
		}
	}
}

func TestClassInfo(t *testing.T) {
	archive := read(t, "pipeline.zip")
	mod := read(t, "workflow/gox.mod")
	for _, cfg := range []xgofront.Config{{GoxMod: mod}, {API: archive}} {
		for _, tc := range []struct {
			name        string
			project, ok bool
		}{
			{"main.flow", true, true}, {"Double.job", false, true}, {"_draft.job", false, true},
			{"helper.xgo", false, false}, {"main.go", false, false}, {"Worker.gox", false, false},
		} {
			p, proj, err := cfg.ClassInfo(tc.name)
			if err != nil || proj != tc.project || (p != nil) != tc.ok || p != nil && p.Class != "Workflow" {
				t.Errorf("%s: %v %v %v", tc.name, p, proj, err)
			}
		}
	}
	cfg := xgofront.Config{API: archive, GoxMod: bytes.ReplaceAll(mod, []byte("*.job"), []byte("*_task.gox"))}
	if p, _, e := cfg.ClassInfo("Worker.job"); e != nil || p != nil {
		t.Fatal(p, e)
	}
	if p, proj, e := cfg.ClassInfo("Worker_task.gox"); e != nil || proj || p == nil {
		t.Fatal(p, proj, e)
	}
	project := &modfile.Project{Ext: ".mine", Class: "Mine", AutoLambdas: map[string]int{"launch": 1}}
	cfg.LookupClass = func(ext string) (*modfile.Project, bool) { return project, ext == project.Ext }
	if p, _, e := cfg.ClassInfo("main.flow"); e != nil || p != nil {
		t.Fatal(p, e)
	}
	if p, proj, e := cfg.ClassInfo("main.mine"); e != nil || !proj || p != project || p.AutoLambdas["launch"] != 1 {
		t.Fatal(p, proj, e)
	}
}
func TestClassInfoErrors(t *testing.T) {
	for _, cfg := range []xgofront.Config{{GoxMod: []byte("bad")}, {API: []byte("bad")}} {
		if p, proj, e := cfg.ClassInfo("main.flow"); e == nil || p != nil || proj {
			t.Fatal(p, proj, e)
		}
	}
	cfg := xgofront.Config{LookupClass: func(string) (*modfile.Project, bool) { panic("bad lookup") }}
	if p, proj, e := cfg.ClassInfo("main.flow"); e == nil || !strings.Contains(e.Error(), "bad lookup") || p != nil || proj {
		t.Fatal(p, proj, e)
	}
}

func TestAddClassImports(t *testing.T) {
	original := xgofront.Config{API: read(t, "pipeline.zip")}
	cfg := original
	for _, name := range []string{"text", "bad-name", "_"} {
		if err := cfg.AddClassImports("unknown.ext", modfile.Import{Name: name, Path: "fmt"}); err == nil {
			t.Errorf("accepted alias for unknown project %q", name)
		}
	}
	if err := cfg.AddClassImports("unknown.ext", modfile.Import{Path: "fmt"}); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"main.flow", "Double.job"} {
		if err := cfg.AddClassImports(file, modfile.Import{Name: "text", Path: "fmt"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := cfg.AddClassImports("main.flow", modfile.Import{Name: "text", Path: "other"}); err == nil {
		t.Fatal("conflicting import")
	}
	p, _, err := cfg.ClassInfo("Double.job")
	if err != nil || p == nil || len(p.Import) != 1 || p.Import[0].Path != "fmt" {
		t.Fatal(p, err)
	}
	generate(t, cfg, map[string][]byte{
		"main.flow":  []byte("text.Println(1)"),
		"Double.job": []byte("text.Println(2)"),
	}, "fmt.Println(1)", "fmt.Println(2)")
	if p, _, err := original.ClassInfo("main.flow"); err != nil || p == nil || len(p.Import) != 0 {
		t.Fatal("import leaked into the original configuration", p, err)
	}
}

func TestClassImportBatch(t *testing.T) {
	c := xgofront.Config{API: read(t, "pipeline.zip"), Declarations: map[string]string{
		"example.org/a": "package a", "example.org/b": "package b",
	}}
	a := modfile.Import{Path: "example.org/a"}
	b := modfile.Import{Name: "a", Path: "example.org/b"}
	if err := c.AddClassImports("main.flow", a, b); err == nil {
		t.Fatal("accepted conflicting imports")
	}
	p, _, err := c.ClassInfo("Work.job")
	if err != nil || p == nil || len(p.Import) != 0 {
		t.Fatal("partial batch", p, err)
	}

	b.Name = "b"
	items := []modfile.Import{a, {Path: a.Path, Name: "a"}, b}
	if err := c.AddClassImports("main.flow", items...); err != nil {
		t.Fatal(err)
	}
	clear(items)
	p, _, err = c.ClassInfo("Work.job")
	if err != nil || p == nil || len(p.Import) != 2 || p.Import[0].Path != a.Path || p.Import[1].Path != b.Path {
		t.Fatal("lost import order or retained the caller's slice", p, err)
	}
}

func TestClassImportDeclaredName(t *testing.T) {
	cfg := xgofront.Config{
		API:          read(t, "pipeline.zip"),
		GoxMod:       append(read(t, "workflow/gox.mod"), []byte("\nimport example.org/tools/v2\n")...),
		Declarations: map[string]string{"example.org/tools/v2": "package tools"},
	}
	if err := cfg.AddClassImports("Double.job", modfile.Import{Name: "tools", Path: "fmt"}); err == nil || !strings.Contains(err.Error(), "tools") {
		t.Fatalf("missed gox.mod name: %v", err)
	}
	// Archive-only imports acquire a name when the compiler loads them.
	cfg.GoxMod = append(read(t, "workflow/gox.mod"), []byte("\nimport fmt\nimport fmt example.org/tools/v2\n")...)
	if _, err := cfg.AST(map[string][]byte{"main.flow": nil}); err == nil || !strings.Contains(err.Error(), "already imports") {
		t.Fatalf("conflicting late import names: %v", err)
	}
}

func TestClassImportLookup(t *testing.T) {
	target := &modfile.Project{Ext: ".flow", Class: "Workflow"}
	other := &modfile.Project{Ext: ".plan", Class: "Plan"}
	cfg := xgofront.Config{LookupClass: func(ext string) (*modfile.Project, bool) {
		if ext == ".alias" || ext == target.Ext {
			return target, true
		}
		return other, ext == other.Ext
	}}
	if err := cfg.AddClassImports("main.alias", modfile.Import{Name: "text", Path: "fmt"}); err != nil {
		t.Fatal(err)
	}
	extended := cfg
	if err := extended.AddClassImports("main.flow", modfile.Import{Name: "log", Path: "example.org/log"}); err != nil {
		t.Fatal(err)
	}
	if p, _, err := extended.ClassInfo("main.alias"); err != nil || p == nil || len(p.Import) != 2 {
		t.Fatal(p, err)
	}
	for _, file := range []string{"main.flow", "main.alias"} {
		if p, _, err := cfg.ClassInfo(file); err != nil || p == nil || len(p.Import) != 1 || p.Import[0].Name != "text" {
			t.Fatal(file, p, err)
		}
	}
	if p, _, err := cfg.ClassInfo("main.plan"); err != nil || p != other || len(target.Import) != 0 || len(other.Import) != 0 {
		t.Fatal("changed shared declarations", p, err)
	}
}

func TestClassImportNames(t *testing.T) {
	const a, b = "example.org/v1", "example.org/v2"
	c := xgofront.Config{API: read(t, "pipeline.zip"), Declarations: map[string]string{a: "// docs\npackage ledger", b: "package ledger"}}
	if err := c.AddClassImports("main.flow", modfile.Import{Path: a}); err != nil {
		t.Fatal(err)
	}
	if err := c.AddClassImports("Work.job", modfile.Import{Name: "ledger", Path: a}); err != nil {
		t.Fatal(err)
	}
	if err := c.AddClassImports("main.flow", modfile.Import{Path: b}); err == nil {
		t.Fatal("accepted duplicate package name")
	}
	p, _, err := c.ClassInfo("main.flow")
	if err != nil || len(p.Import) != 1 {
		t.Fatal(p, err)
	}
}

func TestClassImportLateConflict(t *testing.T) {
	cfg := xgofront.Config{API: read(t, "pipeline.zip")}
	imp := modfile.Import{Path: "fmt"}
	if err := cfg.AddClassImports("main.flow", imp, imp); err != nil {
		t.Fatal(err)
	}
	if p, _, err := cfg.ClassInfo("Work.job"); err != nil || p == nil || len(p.Import) != 1 {
		t.Fatal("duplicate unresolved import", p, err)
	}
	if err := cfg.AddClassImports("Work.job", modfile.Import{Name: "fmt", Path: "embed"}); err != nil {
		t.Fatal(err)
	}
	_, err := cfg.AST(map[string][]byte{"main.flow": []byte("println 1")})
	if err == nil || !strings.Contains(err.Error(), "\"fmt\"") || !strings.Contains(err.Error(), "\"embed\"") {
		t.Fatal("missed conflicting implicit import", err)
	}
}
