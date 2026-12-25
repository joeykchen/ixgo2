package upstream

import (
	"bytes"
	"errors"
	"go/ast"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/goplus/ixgo"
	"github.com/goplus/ixgo/xgobuild"
	"github.com/goplus/mod/modfile"
	"github.com/goplus/xgo/parser"
	"github.com/goplus/xgo/parser/fsx/memfs"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgofront"
)

func (dep sourceImport) sourceDirs() map[string]fs.FS {
	return map[string]fs.FS{dep.path: fstest.MapFS{dep.file: {Data: []byte(dep.src)}}}
}

// Use the same unmodified Go source for the reference compiler, the
// XGo type importer and the executing instance.
func classCompiler(t *testing.T, dep sourceImport) func(*modfile.Project) (*xgobuild.Context, xgofront.Config) {
	t.Helper()
	ctx := ixgo.NewContext(xgobuild.StaticLoad)
	if err := dep.register(ctx); err != nil {
		t.Fatal(err)
	}
	return func(p *modfile.Project) (*xgobuild.Context, xgofront.Config) {
		lookup := func(ext string) (*modfile.Project, bool) {
			if ext == p.Ext {
				return p, true
			}
			return nil, false
		}
		ref := xgobuild.NewContext(ctx)
		ref.LookupClass = lookup
		return ref, xgofront.Config{LookupClass: lookup, SourceDirs: dep.sourceDirs()}
	}
}

type classInput struct {
	filename, source, golden string
	dep                      sourceImport
	project                  *modfile.Project
}

// The upstream tests declare projects either directly or via gox.mod.
// Read their source statements as data without registering global classes.
func readClass(t *testing.T, test string) classInput {
	t.Helper()
	var f classInput
	p := &modfile.Project{}
	var gox string
	literal := func(e ast.Expr) string { return fixtureString(t, e) }
	for n := range ast.Preorder(fixtureBlock(t, gshTests, test)) {
		switch n := n.(type) {
		case *ast.ValueSpec:
			switch n.Names[0].Name {
			case "filename":
				f.filename = literal(n.Values[0])
			case "source":
				f.source = literal(n.Values[0])
			case "pkgPath":
				f.dep.path = literal(n.Values[0])
			}
		case *ast.CallExpr:
			args := n.Args
			switch types.ExprString(n.Fun) {
			case "modfile.Parse":
				gox = literal(args[1].(*ast.CallExpr).Args[0])
			case "ctx.AddImportFile":
				if f.dep.path == "" {
					f.dep.path = literal(args[0])
				}
				f.dep.file, f.dep.src = literal(args[1]), literal(args[2])
			case "RegisterClassFileType":
				p.Ext, p.Class = literal(args[0]), literal(args[1])
			case "gopClTestWith":
				f.filename, f.source, f.golden = literal(args[2]), literal(args[3]), literal(args[4])
			}
		case *ast.AssignStmt:
			if types.ExprString(n.Lhs[0]) == "proj.AutoLambdas" {
				p.AutoLambdas = make(map[string]int)
				for _, item := range n.Rhs[0].(*ast.CompositeLit).Elts {
					pair := item.(*ast.KeyValueExpr)
					count, e := strconv.Atoi(pair.Value.(*ast.BasicLit).Value)
					if e != nil {
						t.Fatal(e)
					}
					p.AutoLambdas[literal(pair.Key)] = count
				}
			}
		}
	}
	if gox != "" {
		config, err := modfile.Parse("gox.mod", []byte(gox), nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(config.Projects) != 1 {
			t.Fatalf("expected one project in %q", gox)
		}
		p = config.Projects[0]
	} else {
		p.FullExt, p.PkgPaths = f.filename, []string{f.dep.path}
	}
	if f.filename == "" || f.source == "" || f.dep.src == "" || p.Class == "" {
		t.Fatal("missing project input", test)
	}
	f.project = p
	return f
}

// Both upstream games have an empty Main. Use a separate file to
// exercise the original MainEntry and real framework package.
func (f classInput) compile(t *testing.T, cfg xgofront.Config, files map[string][]byte, want string, out *bytes.Buffer) *ixgo2.Program {
	t.Helper()
	pkg, err := cfg.Parse(files)
	if err != nil {
		t.Fatal(err)
	}
	generated, err := pkg.ToSource()
	if err != nil {
		t.Fatal(err)
	}
	if string(generated) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", generated, want)
	}
	tree, err := pkg.AST()
	if err != nil {
		t.Fatal(err)
	}
	hosts := ixgo2.PrintBindings(out)
	for name, dep := range tree.Dependencies {
		hosts[name] = ixgo2.SourcePackage(dep.Files)
	}
	p, err := compiler.CompileFiles(map[string]string{
		"gen.go":   string(generated),
		"entry.go": "package main;func Run(){new(" + f.project.Class + ").MainEntry()}",
	}, hosts)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func classEntry(t *testing.T, p *ixgo2.Program) (*ixgo2.Instance, *ixgo2.Func) {
	t.Helper()
	inst, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	entry, err := inst.Bind("Run")
	if err != nil {
		t.Fatal(err)
	}
	return inst, entry
}

func TestReplayXGoLookupClass(t *testing.T) {
	f := readClass(t, "TestContextLookupClass")
	project, dep, filename, src := f.project, f.dep, f.filename, f.source
	newCompiler := classCompiler(t, dep)
	first, cfg := newCompiler(project)
	fsys := memfs.SingleFile(".", filename, src)
	dir := t.TempDir()
	name := filepath.Join(dir, filename)
	if err := os.WriteFile(name, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	// ixgo retains full file names when reading from disk. ixgo2
	// consumes relative names under the host's fs.FS.
	check := func(t *testing.T, c xgofront.Config, files map[string][]byte, want []byte) {
		t.Helper()
		var out bytes.Buffer
		p := f.compile(t, c, files, strings.ReplaceAll(string(want), name, filename), &out)
		checkSourceEntry(t, p, &out, "Run", "42\n")
	}
	read := func(files map[string][]byte, err error) map[string][]byte {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	disk, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	direct := map[string][]byte{filename: []byte(src)}
	for _, tc := range []struct {
		name  string
		parse func() (*xgobuild.Package, error)
		files map[string][]byte
	}{
		{"ParseDir", func() (*xgobuild.Package, error) { return first.ParseDir(dir) }, read(cfg.ReadFiles(os.DirFS(dir)))},
		{"ParseFSDir", func() (*xgobuild.Package, error) { return first.ParseFSDir(fsys, ".") }, read(cfg.ReadFiles(fstest.MapFS{filename: {Data: []byte(src)}}))},
		{"ParseFile", func() (*xgobuild.Package, error) { return first.ParseFile(filename, src) }, direct},
		{"ParseFiles", func() (*xgobuild.Package, error) { return first.ParseFiles([]string{name}) }, map[string][]byte{filename: disk}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pkg, err := tc.parse()
			if err != nil {
				t.Fatal(err)
			}
			want, err := pkg.ToSource()
			if err != nil {
				t.Fatal(err)
			}
			check(t, cfg, tc.files, want)
		})
	}
	other := *project
	other.Import = []*modfile.Import{{Name: "text", Path: "fmt"}}
	second, secondCfg := newCompiler(&other)
	for _, input := range []struct {
		ref *xgobuild.Context
		cfg xgofront.Config
		src string
	}{
		{first, cfg, src}, {second, secondCfg, strings.ReplaceAll(src, "words.", "text.")}, {first, cfg, src},
	} {
		want, e := input.ref.BuildFSDir(memfs.SingleFile(".", filename, input.src), ".")
		if e != nil {
			t.Fatal(e)
		}
		check(t, input.cfg, map[string][]byte{filename: []byte(input.src)}, want)
	}
	if _, err := (xgofront.Config{}).Generate(direct); !errors.Is(err, parser.ErrUnknownFileKind) {
		t.Fatal(err)
	}
	if _, err := cfg.Generate(map[string][]byte{"main.gsh": []byte("echo 1")}); !errors.Is(err, parser.ErrUnknownFileKind) {
		t.Fatal(err)
	}
	fail := cfg
	fail.LookupClass = func(string) (*modfile.Project, bool) { panic("lookup failed") }
	if result, err := fail.Generate(direct); result != nil || err == nil || !strings.Contains(err.Error(), "lookup failed") {
		t.Fatal(result, err)
	}
}
