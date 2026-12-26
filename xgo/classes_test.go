package xgo_test

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"testing"
	"testing/fstest"

	"github.com/goplus/mod/modfile"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
)

func workflow(t *testing.T) (xgo.Host, *modfile.Project) {
	t.Helper()
	framework, err := os.ReadFile("../xgofront/testdata/pipeline/pipeline.go")
	if err != nil {
		t.Fatal(err)
	}
	return workflowWithSource(t, string(framework))
}

// The public API stays fixed while the interpreter uses the supplied implementation.
func workflowWithSource(t *testing.T, source string) (xgo.Host, *modfile.Project) {
	t.Helper()
	api, err := os.ReadFile("../xgofront/testdata/pipeline.zip")
	if err != nil {
		t.Fatal(err)
	}
	cfg := xgofront.Config{API: api, Package: "main"}
	project, _, err := cfg.ClassInfo("main.flow")
	if err != nil {
		t.Fatal(err)
	}
	bindings := ixgo2.Bindings{
		project.PkgPaths[0]: ixgo2.SourcePackage{"pipeline.go": source},
	}
	return xgo.Host{Frontend: cfg, Bindings: bindings}, project
}

func TestDiscoverClasses(t *testing.T) {
	h, project := workflow(t)
	src, err := h.Frontend.AST(map[string][]byte{
		"main.flow":  []byte("var (\ntotal int\nBatch []*Double\nother *Double\nSkip []*int\n)\n"),
		"Double.job": []byte("var count int = 7\nif count!=0 { panic(\"initializer was not guarded\") }\n"),
		"Plain.job":  []byte("total++\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	h = h.WithClasses(func(c *xgo.Classes) (string, error) {
		if c.Root.Name != "Workflow" || len(c.Instances) != 2 {
			t.Fatalf("project: %+v", c)
		}
		if !slices.ContainsFunc(c.Root.Fields, func(v *types.Var) bool {
			return v.Name() == "total" && v.Type() == types.Typ[types.Int]
		}) {
			t.Fatal("missing typed field total")
		}
		if !slices.Equal(c.Groups, []xgo.ClassGroup{{Field: "Batch", Class: "Double"}}) {
			t.Fatalf("groups: %+v", c.Groups)
		}
		var guarded []string
		for _, step := range c.Instances {
			if step.Base != "Step" {
				t.Fatalf("work class: %+v", step)
			}
			if step.Name == "Double" && (len(step.Fields) != 1 || step.Fields[0].Name() != "count") {
				t.Fatalf("fields: %v", step.Fields)
			}
			for range 2 {
				step.GuardInitializer(func(recv *ast.Ident) ast.Expr {
					guarded = append(guarded, step.Name)
					return ast.NewIdent("false")
				})
			}
		}
		if !slices.Equal(guarded, []string{"Double"}) {
			t.Fatalf("guarded %v", guarded)
		}
		return mountDeclarations(t, c), nil
	})
	program, err := h.CompileAST(src)
	if err != nil {
		t.Fatal(err)
	}
	run(t, program)

	other := *project
	other.PkgPaths = []string{"example.org/unrelated"}
	wrong, err := xgo.DiscoverClasses(src, &other)
	if err != nil || len(wrong.Instances) != 0 || len(wrong.Groups) != 0 {
		t.Fatal(wrong, err)
	}
	other.Class = "Missing"
	if _, err := xgo.DiscoverClasses(src, &other); err == nil {
		t.Fatal("missing project accepted")
	}
}

func TestClassAliases(t *testing.T) {
	// Types in a lowered package may refer to the same class through
	// distinct aliases in fields, method receivers and embedded bases.
	const code = `package main
	type Step struct{}
	type Embedded = Step
	type Task struct { *Embedded }
	type Runner = Task
	type Handle = *Task
	type Batch = []Handle
	type Workflow struct { Task Handle; First Batch; Second []*Runner; Other Handle }
	func (*Task) XGo_Init() {}
	func (r *Runner) Main() { r.XGo_Init() }
	`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "class.go", code, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	src := &xgofront.Source{Fset: fset, File: file}
	classes, err := xgo.DiscoverClasses(src, &modfile.Project{
		Class: "Workflow", PkgPaths: []string{"main"}, Works: []*modfile.Class{{Class: "Step", Embedded: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(classes.Instances) != 1 || classes.Instances[0].Base != "Embedded" ||
		!slices.Equal(classes.Groups, []xgo.ClassGroup{{Field: "First", Class: "Task"}, {Field: "Second", Class: "Task"}}) {
		t.Fatalf("wrong class bindings: %+v", classes)
	}
	var receiver string
	classes.Instances[0].GuardInitializer(func(id *ast.Ident) ast.Expr {
		receiver = id.Name
		return ast.NewIdent("true")
	})
	if receiver != "r" {
		t.Fatalf("guarded receiver = %q, want r", receiver)
	}
}

// Work classes without their own Main must not inherit the project launch
// as their entry. A non-embedded class still needs its host attachment.
func TestMethodOnlyWork(t *testing.T) {
	const path = "example.org/book"
	const framework = `package book
type Root struct{}
type PageBase struct{}
func XGot_Root_Main(r any, pages ...any) { r.(interface{ XgoSetup(...any) }).XgoSetup(pages...) }
func (*Root) XgoAttach(any) {}
func (*PageBase) XgoAttach(any) {}
func New(names ...string) any {
	if len(names)!=1 || names[0]!="Page" { panic("missing page") }
	return 1
}
func Lookup(root any, name string) any { return 2 }
func Register(handle, self any, entry func(), clone func(any), fields ...any) {
	if handle==2 && (entry!=nil || self.(interface{ Number() int }).Number()!=3) { panic("invalid work entry") }
}`
	cfg := xgofront.Config{SourceDirs: map[string]fs.FS{path: fstest.MapFS{"book.go": {Data: []byte(framework)}}}}
	src, err := cfg.AST(map[string][]byte{"main.xgo": []byte(`package main
import "example.org/book"
type Root struct{ book.Root }
type Page struct{ book.PageBase; *Root }
func (*Page) Number() int { return 3 }
func (*Root) MainEntry() {}
func (r *Root) Main(){ book.XGot_Root_Main(r, &Page{Root:r}) }
func main(){ new(Root).Main() }
`)})
	if err != nil {
		t.Fatal(err)
	}
	src.Project = &modfile.Project{Class: "Root", PkgPaths: []string{path}, Works: []*modfile.Class{{Class: "PageBase"}}}
	h := xgo.Host{}.WithLifecycle(xgo.ClassLifecycle{New: "book.New", Lookup: "book.Lookup", Register: "book.Register", WorkArgs: true})
	checkMain(t)(h.CompileAST(src))
}

// A different host can mount typed job instances without spelling out their
// constructors, assigning group elements or replacing XGo's singleton.
func mountDeclarations(t *testing.T, classes *xgo.Classes) string {
	t.Helper()
	m := xgo.ClassMount{
		Lookup: strconv.Quote,
		Attach: func(job, handle string) string { return "attach(" + job + "," + handle + ")" },
		Group:  func(g xgo.ClassGroup, reset, put string) string { return "reset,put:=" + reset + "," + put },
	}
	if _, err := classes.MountSource("w.Step", m); err == nil {
		t.Fatal("accepted a non-identifier receiver")
	}
	code, err := classes.MountSource("w", m)
	if err != nil {
		t.Fatal(err)
	}
	return `
func init() {
	w:=new(Workflow)
	w.Main()
	original:=w.Double
	seen:=map[any]any{}
	attach:=func(job,handle any){ seen[handle]=job }
	` + code + `
	if original==nil || seen["Double"]!=original || seen["Plain"]!=w.Plain {panic("wrong singleton")}
	reset(1)
	put(0,7)
	prev:=w.Batch
	reset(1)
	put(0,8)
	if prev[0].Workflow!=w || prev[0]==original || prev[0]==w.Batch[0] || seen[7]!=prev[0] || seen[8]!=w.Batch[0] {panic("wrong group")}
}`
}

func TestClassHost(t *testing.T) {
	base, project := workflow(t)
	lookups := 0
	base.Frontend.LookupClass = func(ext string) (*modfile.Project, bool) {
		if ext == ".flow" {
			lookups++
		}
		return project, ext == ".flow" || ext == ".job"
	}
	var sizes []int
	rejected := errors.New("reject this revision")
	h := base.WithClasses(func(c *xgo.Classes) (string, error) {
		sizes = append(sizes, len(c.Instances))
		if len(sizes) == 2 {
			return "", rejected
		}
		return "", nil
	})
	check := checkMain(t)
	files := map[string][]byte{"main.flow": []byte("var total int"), "First.job": []byte("total++")}
	check(h.Compile(files))
	if p, err := h.Compile(files); p != nil || !errors.Is(err, rejected) {
		t.Fatalf("failed declaration: %v, %v", p, err)
	}
	files["Second.job"] = []byte("total++")
	check(h.Compile(files))
	check(h.CompileFS(fstest.MapFS{
		"go.mod":    {Data: []byte("module example.org/project")},
		"main.flow": {Data: files["main.flow"]},
		"Other.job": {Data: files["First.job"]},
	}))
	src, err := base.Frontend.AST(files)
	if err != nil || src.Project != project {
		t.Fatalf("project identity lost: %v", err)
	}
	check(h.CompileAST(src))
	if !slices.Equal(sizes, []int{1, 1, 2, 1, 2}) || lookups != len(sizes) {
		t.Fatalf("class lookups=%d, instance counts=%v", lookups, sizes)
	}
	plain := map[string][]byte{"main.xgo": []byte("n:=1;_ = n")}
	if _, err := h.Compile(plain); err == nil || len(sizes) != 5 {
		t.Fatalf("class preparation on plain script: %v", err)
	}
	for _, host := range []xgo.Host{base, h.WithClasses(nil)} {
		if _, err := host.Compile(plain); err != nil {
			t.Fatal(err)
		}
	}
	// The same host can serve concurrent edits. The cache protects both
	// project lookup and declarations, including the counters above.
	for range 3 {
		t.Run("shared-cache", func(t *testing.T) {
			t.Parallel()
			if _, err := h.Compile(files); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOnSourceBeforeDeclarations(t *testing.T) {
	h, _ := workflow(t)
	h = h.WithClasses(func(*xgo.Classes) (string, error) {
		t.Fatal("host declarations must not run after source error")
		return "", nil
	})
	stop := errors.New("instrumentation failed")
	count := 0
	h.OnSource = func(src *xgofront.Source, info *types.Info) error {
		count++
		if info == nil || len(info.Defs) == 0 || src.File == nil {
			t.Fatal("missing checked source")
		}
		if len(info.Types) == 0 || info.Scopes[src.File] == nil || info.Selections == nil || info.FileVersions == nil {
			t.Fatal("source hook received partial type information")
		}
		return stop
	}
	data := []byte("var total int\n")
	files := map[string][]byte{"main.flow": data}
	if _, err := h.Compile(files); err != stop {
		t.Fatal(err)
	}
	if _, err := h.CompileFS(fstest.MapFS{"main.flow": {Data: data}}); err != stop {
		t.Fatal(err)
	}
	src, err := h.Frontend.AST(files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.CompileAST(src); err != stop || count != 3 {
		t.Fatal(err, count)
	}
	h.OnSource = func(_ *xgofront.Source, info *types.Info) error {
		if info != nil {
			t.Fatal("type information leaked after disabling class discovery")
		}
		return stop
	}
	if _, err := h.WithClasses(nil).CompileAST(src); err != stop {
		t.Fatal(err)
	}
}

func TestLifecycleWithPlainScripts(t *testing.T) {
	host, _ := workflow(t)
	life := xgo.ClassLifecycle{Setup: "Open", New: "func(...string) any { return nil }"}
	h := host.WithLifecycle(life)
	var plain, projects int
	h.OnSource = func(src *xgofront.Source, info *types.Info) error {
		if src.Project == nil {
			plain++
			if info != nil {
				t.Fatal("plain source passed through class discovery")
			}
		} else {
			projects++
			if info == nil {
				t.Fatal("project missing class type information")
			}
		}
		return nil
	}
	check := checkMain(t)
	files := map[string][]byte{"main.xgo": []byte("n:=1; _=n")}
	check(h.Compile(files))
	check(h.Compile(map[string][]byte{"main.flow": []byte("var n int\nn++")}))
	check(h.CompileFS(fstest.MapFS{"main.gop": {Data: files["main.xgo"]}}))
	if plain != 2 || projects != 1 {
		t.Fatalf("OnSource saw %d scripts and %d projects", plain, projects)
	}
	if _, err := h.WithClasses(life.Source).Compile(files); err == nil {
		t.Fatal("WithClasses accepted a plain script")
	}
}
