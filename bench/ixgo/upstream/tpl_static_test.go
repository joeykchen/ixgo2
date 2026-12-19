package upstream

import (
	"archive/zip"
	"bytes"
	"os"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/ixgo/xgobuild"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgofront"
)

// Supply only the selected gc export files. There is no host importer
// or access to package metadata outside the in-memory archive at runtime.
func staticFrontend(t *testing.T, imports ...string) xgofront.Config {
	t.Helper()
	paths := xgoExportPaths(t)
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	for _, path := range imports {
		data, err := os.ReadFile(paths[path])
		if err != nil {
			t.Fatal(err)
		}
		w, err := writer.CreateHeader(&zip.FileHeader{Name: path + ".a", Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return xgofront.Config{API: archive.Bytes()}
}

const tplHelper = "package tpl\n" + listOperation
const tplPatch = tplPkg + "@patch"

// Reuse both contexts and all bindings, rebuilding the actual program each time.
func TestReplayTPLModes(t *testing.T) {
	report := scanCorpus(t)
	inputs := report.XGoInputs["tplDemo"]
	if len(inputs) != 1 {
		t.Fatal(len(inputs))
	}
	input := inputs[0]
	files := map[string][]byte{"main.xgo": []byte(input)}
	golden := mainScript(t, report, gshTests, "tplGo").Source
	frontend := xgoFrontends(t)
	for _, tc := range []struct {
		name  string
		mode  ixgo.Mode
		count int
	}{
		{"TestTplPatch", xgobuild.NormalizeExport, 1},
		{"TestTplPatchRun", 0, 1},
		{"TestTplPatchStaticLoad", xgobuild.StaticLoad | xgobuild.NormalizeExport, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := ixgo.NewContext(tc.mode)
			b := xgobuild.NewContext(ctx)
			cfg := frontend()
			var out bytes.Buffer
			f := &replayFixture{out: &out}
			hosts := ixgo2.PrintBindings(&out)
			bindTpl(hosts)
			if tc.mode&xgobuild.StaticLoad != 0 {
				if b.Importer != nil {
					t.Fatal("static import")
				}
				cfg = staticFrontend(t, tplPkg, "strconv", errorPackage, "github.com/qiniu/x/stringutil", "strings")
			}
			if tc.mode == 0 {
				patchXGo(t, &cfg, tplPkg, tplPatch, tplHelper)
				hosts[tplPatch] = ixgo2.SourcePackage{"list.go": tplHelper}
			}
			for n := range tc.count {
				referenceOutput.Reset()
				pkg, e := b.ParseFile("main.xgo", input)
				if e != nil {
					t.Fatal(e)
				}
				data, e := pkg.ToSource()
				if e != nil {
					t.Fatal(e)
				}
				if tc.mode&xgobuild.NormalizeExport != 0 && string(data) != golden {
					t.Fatalf("%d: normalized source changed", n)
				}
				if tc.mode == 0 {
					_, e = ctx.RunFile("main.xgo", input, nil)
				} else {
					_, e = ctx.RunFile("main.go", data, nil)
				}
				if e != nil || referenceOutput.String() != "[1 2 3]\n" {
					t.Fatal(e, referenceOutput.String())
				}
				p := compileTPL(t, cfg, files, hosts, string(data))
				for _, budget := range []int{limit, 1} {
					v := (probe{name: "main"}).candidate(p, &out, budget, f)
					if v.Failure != "" || v.Stage != "" || v.Print != referenceOutput.String() {
						t.Fatalf("%d, %d: %+v", n, budget, v)
					}
				}
			}
		})
	}
}

func compileTPL(t *testing.T, cfg xgofront.Config, files map[string][]byte, hosts ixgo2.Bindings, reference string) *ixgo2.Program {
	t.Helper()
	got, err := cfg.Generate(files)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != xgoGolden(reference) {
		t.Fatalf("got:\n%s\nwant:\n%s", got, reference)
	}
	src, err := cfg.AST(files)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Importer == nil {
		if _, err := src.Imports.Import("net/http"); err == nil {
			t.Fatal("static compiler loaded an unlisted package")
		}
	}
	p, err := compiler.CompileAST(src.Fset, src.File, hosts)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
