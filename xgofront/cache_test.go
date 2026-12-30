package xgofront

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/goplus/mod/modfile"
)

const pipePath = "github.com/joeykchen/ixgo2/xgofront/testdata/pipeline"

//go:embed testdata/pipeline.zip
var pipelineAPI []byte

func script(value int) map[string][]byte {
	return map[string][]byte{"main.flow": fmt.Appendf(nil, "emit %d\n", value)}
}

func TestExportCache(t *testing.T) {
	var cache ExportCache
	var first *types.Package
	var last *ast.File
	var count int
	var graph *exportGraph
	for n := range 12 {
		cfg := Config{API: bytes.Clone(pipelineAPI)}
		if n%2 == 0 {
			cfg.Target, _ = cfg.Target.Resolve()
		}
		err := cache.WithAST(cfg, script(n), func(src *Source) error {
			if last == src.File {
				t.Fatal("shared mutable AST")
			}
			last = src.File
			p, err := src.Imports.Import(pipePath)
			if err != nil {
				return err
			}
			if first == nil {
				first = p
			}
			if p != first {
				t.Fatal("same content did not reuse the imported package")
			}
			flow := p.Scope().Lookup("Workflow")
			if pos := src.Fset.Position(flow.Pos()); !strings.HasSuffix(pos.Filename, "pipeline.go") {
				t.Fatal("lost export location", pos)
			}
			// gogen synthesizes the class method from XGot_Workflow_Main.
			if m, _, _ := types.LookupFieldOrMethod(flow.Type(), true, nil, "Main"); m == nil {
				t.Fatal("missing generated method")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		files := 0
		cache.graph.files.Iterate(func(f *token.File) bool {
			files++
			if strings.HasSuffix(f.Name(), ".flow") || f.Name() == "generated.go" {
				t.Fatal("retained project file", f.Name())
			}
			return true
		})
		if n == 0 {
			count = files
			graph = cache.graph
			if graph.archive == nil {
				t.Fatal("missing archive index")
			}
		} else if graph != cache.graph {
			t.Fatal("did not reuse the archive")
		} else if files != count {
			t.Fatal("retained extra files", files, count)
		}
	}
	// An ordinary compilation and another explicit cache own independent graphs.
	cfg := Config{API: pipelineAPI}
	independent := func(src *Source) error {
		p, err := src.Imports.Import(pipePath)
		if p == first {
			t.Fatal("export identity crossed cache boundary")
		}
		return err
	}
	src, err := cfg.AST(script(1))
	if err != nil {
		t.Fatal(err)
	}
	if err = independent(src); err != nil {
		t.Fatal(err)
	}
	if err = new(ExportCache).WithAST(cfg, script(2), independent); err != nil {
		t.Fatal(err)
	}
}

func TestExportCacheSparseImport(t *testing.T) {
	files, dst := token.NewFileSet(), token.NewFileSet()
	var first, gap, last *token.File
	failed := errors.New("partial import")
	g := exportGraph{files: files}
	g.importer = importFunc(func(string) (*types.Package, error) {
		first = files.AddFile("first.go", -1, 0)
		gap = files.AddFile("bad.go", -1, 2)
		files.RemoveFile(gap)
		last = files.AddFile("last.go", -1, 4)
		return nil, failed
	})
	imp, err := g.imports(dst, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := imp.Import("partial"); err != failed {
		t.Fatalf("Import returned %v, want %v", err, failed)
	}
	if dst.File(first.Pos(0)) != first || dst.File(gap.Pos(0)) != nil || dst.File(last.Pos(0)) != last {
		t.Fatal("imported files do not match the surviving export positions")
	}
}

func TestExportCacheInvalidation(t *testing.T) {
	var cache ExportCache
	api := bytes.Clone(pipelineAPI)
	cfg := Config{API: api}
	ok := func(*Source) error { return nil }
	if err := cache.WithAST(cfg, script(1), ok); err != nil {
		t.Fatal(err)
	}
	// Bypassing the cache for host imports must leave the archived graph intact.
	saved := cache.graph
	if err := cache.WithAST(Config{API: api, Importer: Packages{}}, script(1), ok); err != nil || cache.graph != saved {
		t.Fatal("custom imports replaced the archived graph", err)
	}
	broken := map[string][]byte{"main.flow": []byte("func (")}
	if err := cache.WithAST(cfg, broken, ok); err == nil || cache.graph != saved {
		t.Fatal("syntax error lost the warmed graph", err)
	}
	// Mutate the same backing array. A cache keyed on the slice address or
	// length would continue to serve the old package.
	original := cache.graph
	api[0] ^= 1
	if bytes.Equal(api, original.api) {
		t.Fatal("archive was not snapshotted")
	}
	if err := cache.WithAST(cfg, script(2), ok); err == nil || cache.graph != nil {
		t.Fatal("accepted corrupted archive", err)
	}
	api[0] ^= 1
	failed := errors.New("downstream failed")
	if err := cache.WithAST(cfg, script(3), func(*Source) error { return failed }); err != failed || cache.graph != nil {
		t.Fatal("retained failed compilation", err)
	}
	if err := cache.WithAST(cfg, script(4), ok); err != nil || cache.graph == original {
		t.Fatal(err)
	}
	bad := map[string][]byte{"main.flow": []byte("emit undefinedValue")}
	if err := cache.WithAST(cfg, bad, ok); err == nil || cache.graph != nil {
		t.Fatal("retained failed lowering", err)
	}
}

func TestExportCacheCustomSources(t *testing.T) {
	var cache ExportCache
	var archived *types.Package
	files := map[string][]byte{"main.xgo": []byte("echo 42")}
	for n := range 2 {
		name := fmt.Sprintf("local%d", n)
		custom := types.NewPackage("demo", name)
		custom.MarkComplete()
		for _, c := range []Config{
			{Importer: Packages{"demo": custom}},
			{API: pipelineAPI, SourceDirs: map[string]fs.FS{"demo": fstest.MapFS{"local.go": {Data: []byte("package " + name)}}}},
		} {
			before := cache.graph
			err := cache.WithAST(c, files, func(src *Source) error {
				p, err := src.Imports.Import("demo")
				if err != nil || p.Name() != name {
					t.Fatal(p, err)
				}
				if c.Importer != nil {
					return nil
				}
				p, err = src.Imports.Import(pipePath)
				if err != nil || archived != nil && p != archived {
					t.Fatal("lost archive cache with a new source directory", err)
				}
				archived = p
				return nil
			})
			if err != nil || c.Importer != nil && cache.graph != before {
				t.Fatal("custom importer replaced the archive graph", err)
			}
		}
	}
}

func TestExportCacheConcurrent(t *testing.T) {
	var c ExportCache
	var wg sync.WaitGroup
	var framework *types.Package
	cfg := Config{API: pipelineAPI, Builtins: map[string]*types.Signature{"report": builtinSignature(types.Typ[types.Int])}}
	for i := range 16 {
		wg.Go(func() {
			err := c.WithAST(cfg, script(i), func(src *Source) error {
				p, err := src.Imports.Import(pipePath)
				if err != nil {
					return err
				}
				if framework != nil && p != framework {
					t.Error("lost shared import graph")
				}
				framework = p
				found := false
				var stmt ast.Stmt
				ast.Inspect(src.File, func(node ast.Node) bool {
					if s, ok := node.(ast.Stmt); ok {
						stmt = s
					}
					if lit, ok := node.(*ast.BasicLit); ok && lit.Kind == token.INT && lit.Value == fmt.Sprint(i) {
						found = src.Location(lit, stmt) == "main.flow:1:1"
					}
					return true
				})
				if !found {
					t.Errorf("lost project literal %d or position", i)
				}
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func BenchmarkExportCache(b *testing.B) {
	c := Config{API: pipelineAPI}
	files := script(1)
	for _, mode := range []string{"fresh", "cached", "with builtin"} {
		b.Run(mode, func(b *testing.B) {
			c := c
			if mode == "with builtin" {
				c.Builtins = map[string]*types.Signature{"report": builtinSignature(types.Typ[types.Int])}
			}
			var cache ExportCache
			b.ReportAllocs()
			for b.Loop() {
				var err error
				if mode == "fresh" {
					_, err = c.AST(files)
				} else {
					err = cache.WithAST(c, files, func(*Source) error { return nil })
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestExtensionDeclarations(t *testing.T) {
	var cache ExportCache
	var base, extension *types.Package
	cfg := Config{API: pipelineAPI, Declarations: map[string]string{
		"optional/syntax": "package extra; type !!!",
		"optional/types":  "package extra; type T Missing",
	}}
	for _, version := range []string{"v1", "v1", "v2", "v2", ""} {
		if version == "" {
			delete(cfg.Declarations, "example/extra")
		} else {
			cfg.Declarations["example/extra"] = "package " + version + "; type Extra struct{}"
		}
		err := cache.WithAST(cfg, script(1), func(src *Source) error {
			p, err := src.Imports.Import(pipePath)
			if err != nil || base != nil && base != p {
				t.Fatal("framework cache", err)
			}
			base = p
			for _, path := range []string{"optional/syntax", "optional/types"} {
				if _, err := src.Imports.Import(path); err == nil {
					t.Fatal("accepted invalid declarations", path)
				}
			}
			src.Fset.Iterate(func(f *token.File) bool {
				if f.Name() == "example/extra/package.go" && extension != nil && extension.Name() != version {
					t.Fatal("retained obsolete declaration file")
				}
				if strings.HasPrefix(f.Name(), "optional/") {
					t.Fatal("retained failed import", f.Name())
				}
				return true
			})
			got, err := src.Imports.Import("example/extra")
			if version == "" {
				if err == nil {
					t.Fatal("removed extension is still visible")
				}
				return nil
			}
			if err != nil || got.Name() != version {
				t.Fatal(got, err)
			}
			if extension != nil && (extension.Name() == version) != (extension == got) {
				t.Fatal("unexpected extension type identity", extension, got)
			}
			extension = got
			if pos := src.Fset.Position(got.Scope().Lookup("Extra").Pos()); pos.Filename != "example/extra/package.go" {
				t.Fatal("lost declaration position", pos)
			}
			if len(src.Dependencies) != 0 {
				t.Fatal("declarations leaked into VM source")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func builtinSignature(t types.Type) *types.Signature {
	return types.NewSignatureType(nil, nil, nil, types.NewTuple(types.NewParam(token.NoPos, nil, "", t)), nil, false)
}

func TestExportCacheBuiltinIdentity(t *testing.T) {
	var cache ExportCache
	other := types.NewPackage(pipePath, "pipeline")
	foreign := types.NewNamed(types.NewTypeName(token.NoPos, other, "Workflow", nil), types.NewStruct(nil, nil), nil)
	callback := func(v types.Type) *types.Signature {
		arg := types.NewMap(types.Typ[types.Int], types.NewSlice(types.NewPointer(v)))
		result := types.NewTuple(types.NewParam(token.NoPos, nil, "", types.Universe.Lookup("error").Type()))
		return types.NewSignatureType(nil, nil, nil, builtinSignature(arg).Params(), result, false)
	}
	var saved *types.Package
	for _, v := range []types.Type{types.Universe.Lookup("any").Type(), foreign, types.Typ[types.String]} {
		cfg := Config{API: pipelineAPI, Builtins: map[string]*types.Signature{"report": builtinSignature(callback(v))}}
		err := cache.WithAST(cfg, script(1), func(src *Source) error {
			p, err := src.Imports.Import(pipePath)
			if err != nil {
				return err
			}
			if saved == nil {
				saved = p
			}
			if (v == foreign) == (saved == p) {
				t.Fatalf("unexpected archive reuse for %v", v)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestExportCacheClassOverrides(t *testing.T) {
	var cache ExportCache
	base := Config{API: pipelineAPI}
	project := func(c Config) *modfile.Project {
		t.Helper()
		var p *modfile.Project
		if err := cache.WithAST(c, script(1), func(src *Source) error {
			p = src.Project
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return p
	}
	archived := project(base)
	extended := base
	if err := extended.AddClassImports("main.flow", modfile.Import{Name: "text", Path: "fmt"}); err != nil {
		t.Fatal(err)
	}
	if p := project(extended); p == archived || len(p.Import) != 1 {
		t.Fatal("missing private class import", p)
	}
	explicit := base
	explicit.GoxMod = []byte("xgo 1.8.0\nproject main.flow Workflow " + pipePath + "\nclass -embed *.task Step\n")
	if p := project(explicit); p == archived || p.Works[0].Ext != ".task" {
		t.Fatal("ignored explicit gox.mod", p)
	}
	override := *archived
	explicit.LookupClass = func(ext string) (*modfile.Project, bool) {
		return &override, ext == ".flow"
	}
	if p := project(explicit); p != &override {
		t.Fatal("ignored custom class lookup")
	}
	if p := project(base); p != archived || len(p.Import) != 0 || len(p.Works) != 1 {
		t.Fatal("archive project replaced or mutated", p)
	}
}

func TestExportCacheKey(t *testing.T) {
	var cache ExportCache
	files := map[string][]byte{"main.xgo": []byte("echo 1")}
	ok := func(*Source) error { return nil }
	var previous *exportGraph
	for _, target := range []Target{{GOOS: "js", GOARCH: "wasm"}, {GOOS: "linux", GOARCH: "amd64"}} {
		cfg := Config{Target: target}
		if err := cache.WithAST(cfg, files, ok); err != nil || cache.graph == previous {
			t.Fatal("unexpected target cache hit", err)
		}
		previous = cache.graph
	}
	if err := cache.WithAST(Config{Target: previous.target, API: []byte{}}, files, ok); err == nil {
		t.Fatal("empty archive reused nil API")
	}
}
