package xgofront_test

import (
	"bytes"
	"embed"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgofront"
)

const framework = "github.com/joeykchen/ixgo2/xgofront/testdata/pipeline"

//go:embed testdata/workflow/* testdata/pipeline/pipeline.go testdata/pipeline.zip
var examples embed.FS

func read(t *testing.T, path string) []byte {
	t.Helper()
	data, err := examples.ReadFile("testdata/" + path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func check(t *testing.T, path string, src []byte, imp types.Importer) *types.Package {
	t.Helper()
	files := token.NewFileSet()
	f, err := parser.ParseFile(files, "source.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	conf := types.Config{Importer: imp}
	pkg, err := conf.Check(path, files, []*ast.File{f}, nil)
	if err != nil {
		t.Fatalf("type checking %s: %v\n%s", path, err, src)
	}
	return pkg
}

func generate(t *testing.T, c xgofront.Config, files map[string][]byte, want ...string) []byte {
	t.Helper()
	got, err := c.Generate(files)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range want {
		if !bytes.Contains(got, []byte(s)) {
			t.Errorf("missing %q in\n%s", s, got)
		}
	}
	return got
}

func TestPlain(t *testing.T) {
	generate(t, xgofront.Config{}, map[string][]byte{
		"calc.xgo":       []byte("echo twice(21)\n"),
		"helper.xgo":     read(t, "workflow/helper.xgo"),
		"sub/other.xgo":  []byte("bad script"),
		"other_test.xgo": []byte("bad script"),
		"unused.job":     []byte("bad script"),
	}, "const _ = true", "func main()", "fmt.Println(twice(21))", "func twice(")
	named := generate(t, xgofront.Config{}, map[string][]byte{"math.xgo": []byte("package arithmetic\nfunc Add(a,b int) int { return a+b }")}, "package arithmetic")
	check(t, "arithmetic", named, nil)
}

func TestWorkflow(t *testing.T) {
	api := read(t, "pipeline.zip")
	dir, err := fs.Sub(examples, "testdata/workflow")
	if err != nil {
		t.Fatal(err)
	}
	c := xgofront.Config{API: api}
	files, err := c.ReadFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	mod := read(t, "workflow/gox.mod")
	injected := xgofront.Packages{framework: check(t, framework, read(t, "pipeline/pipeline.go"), nil)}
	fromZip := generate(t, c, files,
		"type Double struct", "type Workflow struct", "this.total = 21",
		"this.total = twice(this.total)", "this.Emit(this.total)",
		"pipeline.XGot_Workflow_Main(this, _xgo_obj0)", "new(Workflow).Main()")
	check(t, "main", fromZip, injected)
	fromTypes := generate(t, xgofront.Config{GoxMod: mod, Importer: injected}, files)
	if !bytes.Equal(fromTypes, fromZip) {
		t.Fatalf("archive and injected types differ\n%s\n%s", fromZip, fromTypes)
	}
	// An explicit gox.mod can choose other extensions for the same package.
	mod = bytes.ReplaceAll(mod, []byte("*.job"), []byte("*_worker.gox"))
	files["Double_worker.gox"] = files["Double.job"]
	delete(files, "Double.job")
	g := generate(t, xgofront.Config{GoxMod: mod, API: api}, files, "//line Double_worker.gox:1")
	check(t, "main", g, injected)
}

func TestFailuresAndRebuild(t *testing.T) {
	bad := map[string][]byte{"main.xgo": []byte("echo (\n")}
	c := xgofront.Config{}
	for _, tc := range []struct {
		c     xgofront.Config
		files map[string][]byte
		want  string
	}{
		{c, nil, "expected one XGo"},
		{c, bad, "main.xgo"},
		{c, map[string][]byte{"main.xgo": []byte("import \"example.invalid/unknown\"")}, "example.invalid/unknown"},
		{xgofront.Config{API: []byte("broken")}, nil, "XGo API"},
		{xgofront.Config{GoxMod: []byte("bad declaration")}, nil, "gox.mod"},
		{xgofront.Config{Package: "main"}, map[string][]byte{"lib.xgo": []byte("package lib")}, "main"},
		{c, map[string][]byte{"a.xgo": []byte("package a"), "b.xgo": []byte("package b")}, "expected one XGo"},
	} {
		if got, err := tc.c.Generate(tc.files); got != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("wanted error containing %q, got %v, %s", tc.want, err, got)
		}
	}
	bad["main.xgo"] = []byte("echo 42\n")
	generate(t, c, bad, "fmt.Println(42)")
}

func TestASTLocations(t *testing.T) {
	src, err := (xgofront.Config{}).AST(map[string][]byte{
		"main.xgo":   []byte("echo twice(21)\n"),
		"helper.xgo": []byte("func twice(x int) int {\n return x*2\n}\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"main": "main.xgo:1:1", "twice": "helper.xgo:2:1"}
	for _, decl := range src.File.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		stmt := fn.Body.List[0]
		if got := src.Location(stmt, stmt); got != want[fn.Name.Name] {
			t.Errorf("%s: got %q, want %q", fn.Name.Name, got, want[fn.Name.Name])
		}
		delete(want, fn.Name.Name)
	}
	if len(want) > 0 {
		t.Errorf("missing functions: %v", want)
	}
}

func TestReadFiles(t *testing.T) {
	dir := fstest.MapFS{
		"main.flow":              {Data: []byte("stage")},
		"Double.job":             {Data: []byte("worker")},
		"Other.task":             {},
		"helper.xgo":             {},
		"old.gop":                {},
		"Contest.gox":            {},
		"Link.job":               {Mode: fs.ModeSymlink, Data: []byte("Double.job")},
		".ignore.job":            {},
		"helper_test.xgo":        {},
		"A_test.gox":             {},
		"Other_test.job":         {},
		"assets/bad.job":         {},
		"directory.job/file.xgo": {},
		"data.json":              {},
	}
	api := read(t, "pipeline.zip")
	mod := bytes.ReplaceAll(read(t, "workflow/gox.mod"), []byte("*.job"), []byte("*.task"))
	for _, tc := range []struct {
		config xgofront.Config
		want   []string
	}{
		{xgofront.Config{}, []string{"Contest.gox", "helper.xgo", "old.gop"}},
		{xgofront.Config{API: api}, []string{"Contest.gox", "Double.job", "helper.xgo", "main.flow", "old.gop"}},
		{xgofront.Config{API: api, GoxMod: mod}, []string{"Contest.gox", "Other.task", "helper.xgo", "main.flow", "old.gop"}},
	} {
		files, err := tc.config.ReadFiles(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, tc.want) {
			t.Errorf("got %v, want %v", got, tc.want)
		}
	}
	for _, c := range []xgofront.Config{{API: []byte("broken")}, {GoxMod: []byte("invalid")}} {
		if _, err := c.ReadFiles(dir); err == nil {
			t.Error("invalid configuration accepted")
		}
	}
}

// XGo can synthesize positionless statements. Closure ownership must still
// follow lexical scope, including an iterator's yield body.
func TestGoCompilerAST(t *testing.T) {
	src, err := (xgofront.Config{}).AST(map[string][]byte{"Flow.gox": []byte(`
var (
 start = 4
)
func each(yield func(int)bool){yield(2);yield(3)}
sum:=start
for n:=range each {
    add:=func(){sum+=n}
    add()
}
echo sum
`)})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		runAST(t, src, nil, "9\n")
	}
}

func runAST(t *testing.T, src *xgofront.Source, bindings ixgo2.Bindings, want string) {
	t.Helper()
	var out bytes.Buffer
	hosts := ixgo2.PrintBindings(&out)
	maps.Copy(hosts, bindings)
	p, err := compiler.CompileAST(src.Fset, src.File, hosts)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	fn, err := i.Bind("main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fn.Call(); err != nil || out.String() != want {
		t.Fatalf("got %q, %v; want %q", out.String(), err, want)
	}
}

func TestCheckCurrentTree(t *testing.T) {
	api := check(t, "api", []byte("package api; func Double(n int) int {return 2*n}"), nil)
	sig := api.Scope().Lookup("Double").(*types.Func).Signature()
	cfg := xgofront.Config{Builtins: map[string]*types.Signature{"twice": sig}}
	src, err := cfg.AST(map[string][]byte{"main.xgo": []byte("var answer = twice(21)\necho answer\n")})
	if err != nil {
		t.Fatal(err)
	}
	delete(cfg.Builtins, "twice")
	pkg, info, err := src.Check()
	if err != nil {
		t.Fatal(err)
	}
	if len(info.InitOrder) != 1 || info.InitOrder[0].Lhs[0] != pkg.Scope().Lookup("answer") {
		t.Fatalf("unexpected initializers %v", info.InitOrder)
	}
	call := info.InitOrder[0].Rhs.(*ast.CallExpr)
	id := call.Fun.(*ast.Ident)
	if info.Uses[id] != pkg.Scope().Lookup("twice") || info.TypeOf(call) != types.Typ[types.Int] {
		t.Fatal("missing host function or call type")
	}
	partial := &types.Info{Uses: map[*ast.Ident]types.Object{}}
	checked, err := src.CheckInfo(partial)
	if err != nil || partial.Uses[id] != checked.Scope().Lookup("twice") || partial.Types != nil {
		t.Fatal("partial type information", err)
	}
	id.Name = "missing"
	if _, err := src.CheckInfo(nil); err == nil {
		t.Fatal("nil info disabled type checking")
	}
	if _, _, err := src.Check(); err == nil {
		t.Fatal("stale type information after edit")
	}
	id.Name = "twice"
	next, _, err := src.Check()
	if err != nil || next == pkg {
		t.Fatalf("fresh check: %v", err)
	}
}

func TestBuiltinScopes(t *testing.T) {
	pkg := check(t, "api", []byte(`package api
func Double(n int)int{return n+n}
func Text(s string)string{return s}
type T int
func(T) Fn(){}
`), nil)
	sig := pkg.Scope().Lookup("Double").(*types.Func).Signature()
	cfg := xgofront.Config{Builtins: map[string]*types.Signature{"twice": sig}}
	files := map[string][]byte{"main.xgo": []byte("echo twice(21)\n")}
	for range 2 {
		src, err := cfg.AST(files)
		if err != nil {
			t.Fatal(err)
		}
		runAST(t, src, ixgo2.Bindings{"twice": func(n int) int { return n + n }}, "42\n")
	}
	if _, err := (xgofront.Config{}).Generate(files); err == nil {
		t.Fatal("builtin leaked across compilers")
	}
	shadow := map[string][]byte{"main.xgo": []byte("twice:=1\necho twice\n")}
	generate(t, cfg, shadow, "fmt.Println(twice)")
	cfg.Builtins["twice"] = pkg.Scope().Lookup("Text").(*types.Func).Signature()
	if _, err := cfg.Generate(files); err == nil {
		t.Fatal("wrong argument accepted")
	}
	method := pkg.Scope().Lookup("T").Type().(*types.Named).Method(0).Signature()
	for name, invalid := range map[string]*types.Signature{"_": sig, "pkg.name": sig, "none": nil, "method": method} {
		cfg.Builtins = map[string]*types.Signature{name: invalid}
		if _, err := cfg.AST(shadow); err == nil || !strings.Contains(err.Error(), "invalid builtin") {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
