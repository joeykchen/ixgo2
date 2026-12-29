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

func linkedWorkflow(t *testing.T) (xgo.Host, *modfile.Project) {
	t.Helper()
	h, project := workflow(t)
	h.Bindings[project.PkgPaths[0]].(ixgo2.SourcePackage)["native.go"] = `package pipeline
func (*Workflow) XgoAttach(any) {}
func (*Workflow) XgoNative() any { return nil }
func (*Step) XgoAttach(any) {}
`
	return h.WithLifecycle(xgo.ClassLifecycle{Factory: "Build"}), project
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
	h.OnSource = func(src *xgofront.Source, _ *types.Info) error {
		c, err := xgo.DiscoverClasses(src, src.Project)
		if err != nil {
			return err
		}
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
		file, err := parser.ParseFile(src.Fset, "extra.go", `package main
func init() {
    w:=new(Workflow)
    w.Main()
    if w.Double==nil || w.Plain==nil || w.Double.Workflow!=w || w.Plain.Workflow!=w {
        panic("wrong singleton")
    }
}`, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		src.File.Decls = append(src.File.Decls, file.Decls...)
		return nil
	}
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
func XGot_Root_Main(r any, pages ...any) {
    if len(pages)!=1 || pages[0].(interface{Number()int}).Number()!=3 { panic("wrong work instance") }
    Mount(r,pages...)
}
func Mount(any,...any)
func (*Root) XgoNative()any {return nil}
func (*Root) XgoAttach(any) {}
func (*PageBase) XgoAttach(any) {}
`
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
	var registered bool
	model := ixgo2.ClassModel{
		New: func(names ...string) any {
			if !slices.Equal(names, []string{"Page"}) {
				t.Fatalf("wrong names %v", names)
			}
			return 1
		},
		Lookup: func(any, string) any { return 2 },
		Register: func(raw any, inst ixgo2.ClassInstance) {
			if raw == 2 {
				registered = true
				inst.Run() // A method-only work has no entry.
			}
		},
	}
	h := xgo.Host{Bindings: ixgo2.Bindings{path + ".Mount": ixgo2.BindClasses(model)}}.WithLifecycle(xgo.ClassLifecycle{Factory: "Build", WorkArgs: true})
	checkMain(t)(h.CompileAST(src))
	if !registered {
		t.Fatal("method-only work not registered")
	}
}

func TestClassHost(t *testing.T) {
	h, project := linkedWorkflow(t)
	lookups := 0
	h.Frontend.LookupClass = func(ext string) (*modfile.Project, bool) {
		if ext == ".flow" {
			lookups++
		}
		return project, ext == ".flow" || ext == ".job"
	}
	var sizes []int
	rejected := errors.New("reject this revision")
	revisions := 0
	h.OnSource = func(src *xgofront.Source, info *types.Info) error {
		if src.Project != nil {
			revisions++
			if revisions == 2 {
				return rejected
			}
		}
		return nil
	}
	check := func(p *ixgo2.Program, err error) {
		checkMain(t)(p, err)
		sizes = append(sizes, len(p.Classes().Works))
	}
	files := map[string][]byte{"main.flow": []byte("var total int"), "First.job": []byte("total++")}
	check(h.Compile(files))
	if p, err := h.Compile(files); p != nil || !errors.Is(err, rejected) {
		t.Fatalf("failed revision: %v, %v", p, err)
	}
	files["Second.job"] = []byte("total++")
	check(h.Compile(files))
	check(h.CompileFS(fstest.MapFS{
		"go.mod":    {Data: []byte("module example.org/project")},
		"main.flow": {Data: files["main.flow"]},
		"Other.job": {Data: files["First.job"]},
	}))
	src, err := h.Frontend.AST(files)
	if err != nil || src.Project != project {
		t.Fatalf("project identity lost: %v", err)
	}
	check(h.CompileAST(src))
	if !slices.Equal(sizes, []int{1, 2, 1, 2}) || lookups != 5 || revisions != 5 {
		t.Fatalf("class lookups=%d, instance counts=%v", lookups, sizes)
	}
	plain := map[string][]byte{"main.xgo": []byte("n:=1;_ = n")}
	if _, _, err := h.CompileProject(plain); err == nil || revisions != 5 {
		t.Fatalf("class preparation on plain script: %v", err)
	}
	// The same host can serve concurrent edits. The cache protects both
	// project lookup and source hooks, including the counters above.
	for range 3 {
		t.Run("shared-cache", func(t *testing.T) {
			t.Parallel()
			if _, err := h.Compile(files); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOnSourceBeforeLinking(t *testing.T) {
	base, _ := workflow(t)
	// This invalid lifecycle would fail if linking continued after OnSource.
	h := base.WithLifecycle(xgo.ClassLifecycle{})
	stop := errors.New("instrumentation failed")
	count := 0
	h.OnSource = func(src *xgofront.Source, info *types.Info) error {
		count++
		if info == nil || len(info.Defs) == 0 || len(info.Types) == 0 || info.Scopes[src.File] == nil || info.Selections == nil || info.FileVersions == nil {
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
	base.OnSource = func(_ *xgofront.Source, info *types.Info) error {
		if info != nil {
			t.Fatal("type information leaked after disabling class discovery")
		}
		return stop
	}
	if _, err := base.CompileAST(src); err != stop {
		t.Fatal(err)
	}
}

func TestLifecycleWithPlainScripts(t *testing.T) {
	host, _ := vmWorkflow(t, ixgo2.ClassModel{New: func(...string) any { return 1 }, Register: func(any, ixgo2.ClassInstance) {}}, false)
	life := xgo.ClassLifecycle{Factory: "Build"}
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
}
