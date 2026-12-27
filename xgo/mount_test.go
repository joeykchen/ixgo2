package xgo_test

import (
	"encoding/json"
	"go/ast"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgo/dynamic"
)

func TestClassLaunch(t *testing.T) {
	h, project := workflowWithSource(t, `package pipeline
	type Workflow struct{}
	func XGot_Workflow_Main(p interface{Open()}, steps ...interface{Main()}) { p.Open() }
	func New(names ...string) any { return 37 }
	func (w *Workflow) XgoNative() any { return 37 }
	`)
	path := project.PkgPaths[0]
	var constructed, launched int
	h.Bindings[path+".Record"] = ixgo2.HostFunc[func(any)](func(f ixgo2.CallFrame) {
		if v := f.Any(0); v != 37 {
			t.Fatalf("setup received %v", v)
		}
		constructed++
	})
	h.Bindings[path+".Launch"] = ixgo2.HostFunc[func(any)](func(f ixgo2.CallFrame) {
		if v := f.Any(0); v != 37 {
			t.Fatalf("launcher received %v", v)
		}
		launched++
	})
	life := xgo.ClassLifecycle{
		Setup: "Open", New: "pipeline.New", Project: "pipeline.Record(raw)",
		Factory: "MakeProject", Launch: "pipeline.Launch",
	}
	h = h.WithLifecycle(life)
	for _, tc := range []struct {
		name, main     string
		builds, starts int
	}{
		{"generated", "", 1, 1},
		{"explicit matching call", "func main(){new(Workflow).Main()}", 1, 0},
		{"explicit empty body", "func main(){}", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, plan, err := h.CompileProject(map[string][]byte{
				"main.flow":  []byte("var total int\ntotal++\n"),
				"helper.xgo": []byte("func Manual(){new(Workflow).Main()}\n" + tc.main + "\n"),
			})
			if err != nil {
				t.Fatal(err)
			}
			if plan.CustomMain != (tc.main != "") || plan.Factory != life.Factory {
				t.Fatalf("unexpected project entry %+v", plan)
			}
			meta := p.Classes()
			if meta == nil || meta.Factory != life.Factory || meta.Root.Name != "Workflow" || meta.CustomMain != plan.CustomMain {
				t.Fatalf("missing program class metadata: %+v", meta)
			}
			meta.Root.Name = "changed"
			if p.Classes().Root.Name != "Workflow" {
				t.Fatal("program class metadata is not detached")
			}
			data, err := ixgo2.MarshalBytecode(p)
			if err != nil {
				t.Fatal(err)
			}
			loaded, err := (ixgo2.LoadOptions{}).LoadBytecode(data, h.Bindings)
			if err != nil || loaded.Classes() == nil || loaded.Classes().Factory != life.Factory {
				t.Fatalf("class metadata round trip: %v, %v", loaded, err)
			}
			for _, program := range []*ixgo2.Program{p, ixgotest.Rebind(t, p, h.Bindings)} {
				constructed, launched = 0, 0
				ixgotest.Run(t, program, "MakeProject")
				ixgotest.Run(t, program, "Manual")
				if constructed != 2 || launched != 0 {
					t.Fatalf("explicit constructions: %d, %d launches", constructed, launched)
				}
				constructed = 0
				run(t, program)
				if constructed != tc.builds || launched != tc.starts {
					t.Fatalf("main: %d constructions, %d launches", constructed, launched)
				}
			}
		})
	}
	src, err := h.Frontend.AST(map[string][]byte{"main.flow": []byte("var total int\n")})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range src.File.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "main" {
			fn.Body.List = append(fn.Body.List, &ast.EmptyStmt{})
		}
	}
	if _, err = h.CompileAST(src); err == nil || !strings.Contains(err.Error(), "new(Workflow).Main()") {
		t.Fatalf("unrecognized generated entry: %v", err)
	}
}

func TestClassLifecycle(t *testing.T) {
	host, project := workflow(t)
	// The source binding keeps a runtime-only bit on the embedded base.
	pkg := host.Bindings[project.PkgPaths[0]].(ixgo2.SourcePackage)
	pkg["pipeline.go"] = strings.Replace(pkg["pipeline.go"], "type Step struct{}", "type Step struct{Restored bool}", 1)
	host = host.WithClasses(func(c *xgo.Classes) (string, error) {
		decls, err := c.LifecycleSource(xgo.ClassLifecycle{
			Setup: "Open", New: "open", Lookup: "lookup", Group: "batch",
			Project:   "if raw!=s.Double.count {panic(\"wrong project\")}",
			CloneFlag: "Restored",
			Bind: func(xgo.Class) (string, string) {
				return "s.Step.Restored=cloned; jobs[raw]=s; forks[raw]=fork", "next.count++"
			},
		})
		if err != nil {
			return "", err
		}
		return decls + `
var jobs=map[any]*Double{}
var forks=map[any]func(any){}
func open(names ...string) any {
	if len(names)!=1 || names[0]!="Double" {panic("wrong jobs")}
	return 8
}
func lookup(project any, name string) any {
	if project!=8 || name!="Double" {panic("wrong lookup")}
	return 0
}
func batch(project any, field, class string, reset func(int), put func(int,any)){
	if project!=8 || field!="Batch" || class!="Double" {panic("wrong batch")}
	reset(1)
	put(0,1)
}
func init(){
	w:=new(Workflow)
	w.Main()
	w.Open()
	if jobs[0]!=w.Double || jobs[1]!=w.Batch[0] || jobs[1].Workflow!=w {panic("mount failed")}
	jobs[1].Main()
	jobs[1].count=23
	forks[1](2)
	jobs[2].Main()
	forks[2](3)
	jobs[3].Main()
	if jobs[1].count!=23 || jobs[2].count!=25 || jobs[3].count!=27 {panic("fork failed")}
}
`, nil
	})
	check := checkMain(t)
	check(host.Compile(map[string][]byte{
		"main.flow":  []byte("var Batch []*Double\n"),
		"Double.job": []byte("var count int = 7\ncount++\n"),
	}))
}

func TestClassLifecycleOptions(t *testing.T) {
	classes := xgo.Classes{Root: xgo.Class{Name: "Workflow"}}
	l := xgo.ClassLifecycle{Setup: "Open", New: "open"}
	if src, err := classes.LifecycleSource(l); err != nil || strings.Contains(src, "raw") {
		t.Fatalf("unexpected project-only setup: %s, %v", src, err)
	}
	classes.Instances = []xgo.Class{{Name: "Task"}}
	if _, err := classes.LifecycleSource(l); err == nil {
		t.Fatal("accepted a missing job binding")
	}
	l.Lookup = "lookup"
	l.Bind = func(xgo.Class) (string, string) { return "attach(s,raw)", "" }
	if src, err := classes.LifecycleSource(l); err != nil || strings.Contains(src, "fork") || !strings.Contains(src, "cloned bool") {
		t.Fatalf("unexpected lifecycle without cloning: %s, %v", src, err)
	}
	auto := xgo.ClassLifecycle{New: "open", Lookup: "lookup", Register: "register"}
	if src, err := classes.LifecycleSource(auto); err != nil || strings.Contains(src, "cloned") || strings.Contains(src, ",false") {
		t.Fatalf("default registration should not pass a clone flag: %s, %v", src, err)
	}
	l.CloneFlag = "base.flag"
	if _, err := classes.LifecycleSource(l); err == nil {
		t.Fatal("accepted a selector for the clone field")
	}
	l.CloneFlag = ""
	l.Launch = "launch"
	if _, err := l.EntrySource("Workflow"); err == nil {
		t.Fatal("accepted launcher without factory")
	}
	l.Factory = "Create"
	l.Launch = "launch()"
	if _, err := l.EntrySource("Workflow"); err == nil {
		t.Fatal("accepted invalid launch name")
	}
}

func TestClassWorkArgs(t *testing.T) {
	h, project := workflowWithSource(t, `package pipeline
	type Workflow struct{}
	type Step struct{}
	func (w *Workflow) Emit(n int){Record(n)}
	var original []any
	func XGot_Workflow_Main(w interface{ Open(...any) }, steps ...any) {
		original = steps
		w.Open(steps...)
	}
	func New(names ...string) any {
		if len(names)!=2 || names[0]!="Alpha" || names[1]!="Beta" { panic("wrong work order") }
		return 0
	}
	func Lookup(root any, name string) any {
		if name=="Alpha" {return 0}
		return 1
	}
	func Attach(handle, item any) {
		if item!=original[handle.(int)] {panic("work instance replaced")}
		item.(interface{Main()}).Main()
	}
	`)
	path := project.PkgPaths[0]
	h.Frontend.GoxMod = []byte("xgo 1.8.0\nproject main.flow Workflow " + path + "\nclass *.job Step\n")
	var seen int
	h.Bindings[path+".Record"] = func(n int) { seen = n }
	h = h.WithLifecycle(xgo.ClassLifecycle{
		Setup: "Open", New: "pipeline.New", Lookup: "pipeline.Lookup", WorkArgs: true,
		Bind: func(xgo.Class) (string, string) { return "pipeline.Attach(raw,s)", "" },
	})
	p, err := h.Compile(map[string][]byte{
		"main.flow": []byte("var total int\n"),
		"Alpha.job": []byte("total = 17\n"),
		"Beta.job":  []byte("emit total + 1\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, program := range []*ixgo2.Program{p, ixgotest.Rebind(t, p, h.Bindings)} {
		seen = 0
		run(t, program)
		if seen != 18 {
			t.Fatalf("work entries produced %d, want 18", seen)
		}
	}
}

func TestClassFields(t *testing.T) {
	h, _ := workflowWithSource(t, `package pipeline
	type Workflow struct{ handle any }
	type Step struct{ Restored bool }
	func XGot_Workflow_Main(w interface{ XgoSetup() }, steps ...interface{ Main() }) { w.XgoSetup() }
	func New(names ...string) any { return 0 }
	func Lookup(handle any, name string) any { return 1 }
	func (w *Workflow) XgoAttach(handle any) { w.handle = handle }
	func (s *Step) XgoAttach(handle any, cloned bool) { s.Restored = cloned }
	var fields = map[any][]any{}
	var entries = map[any]func(){}
	var forks = map[any]func(any){}
	func Scalar(address any) any { return address }
	func Register(handle, self any, entry func(), fork func(any), pairs ...any) {
		fields[handle], entries[handle], forks[handle] = pairs, entry, fork
	}
	func (w *Workflow) XgoNative() any {
		root := fields[w.handle]
		if len(root)!=10 || root[0]!="total" || root[2]!="amount" || root[4]!="title" ||
			root[6]!="active" || root[8]!="dynamic" || forks[w.handle]!=nil { panic("project fields") }
		entries[w.handle]()
		if *root[1].(*int)!=1 { panic("project entry") }
		job := fields[1]
		if len(job)!=4 || job[0]!="count" || job[2]!="data" { panic("work fields") }
		entries[1]()
		*job[1].(*int)=20
		*job[3].(*int)=7
		forks[1](2)
		entries[2]()
		clone := fields[2]
		if *clone[1].(*int)!=21 || *clone[3].(*int)!=7 { panic("clone lost values") }
		*clone[3].(*int)=9
		return *job[1].(*int)==20 && *job[3].(*int)==7
	}
	`)
	var life xgo.ClassLifecycle
	if err := json.Unmarshal([]byte(`{
		"new":"pipeline.New", "lookup":"pipeline.Lookup", "register":"pipeline.Register",
		"clone_flag":"Restored", "factory":"Start",
		"fields":{"scalar":"pipeline.Scalar","named":{"main.Buffer":{"pointer":"Ptr","clone":"Detach"}}}
	}`), &life); err != nil {
		t.Fatal(err)
	}
	p, plan, err := h.WithLifecycle(life).CompileProject(map[string][]byte{
		"main.flow": []byte(`var (
			total int
			amount float64
			title string
			active bool
			dynamic any
			skip int32
			custom Unit
		)
		total++
		`),
		"Double.job": []byte("var (\ncount int = 7\ndata Alias\nskip []int\n)\ncount++\n"),
		"buffer.xgo": []byte(`package main
			type Unit int
			type Buffer struct{ p *int }
			type Alias = Buffer
			func (b *Buffer) Ptr() any {
				if b.p==nil { b.p=new(int) }
				return b.p
			}
			func (b *Buffer) Detach() { v:=*b.p; b.p=&v }
		`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Factory != "Start" || plan.Root.CanClone || len(plan.Root.Fields) != 5 || len(plan.Works) != 1 {
		t.Fatalf("unexpected lifecycle %+v", plan)
	}
	work := plan.Works[0]
	if work.Name != "Double" || !work.CanClone || len(work.Fields) != 2 || work.Fields[0].Type != "int" ||
		work.Fields[1] != (dynamic.ClassField{Name: "data", Type: "main.Buffer", Pointer: "Ptr", Clone: "Detach"}) {
		t.Fatalf("unexpected work %+v", work)
	}
	data, err := ixgo2.MarshalEntryPoints(p, plan.Factory)
	if err != nil {
		t.Fatal(err)
	}
	trimmed, err := h.LoadBytecode(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []*ixgo2.Program{p, ixgotest.Rebind(t, p, h.Bindings), trimmed} {
		if got := ixgotest.Run(t, q, plan.Factory).Interface(); got != true {
			t.Fatalf("clone shares field storage: %v", got)
		}
	}
}

func TestCompileProjectErrors(t *testing.T) {
	h, _ := workflow(t)
	plain := map[string][]byte{"main.xgo": []byte("println 1")}
	life := xgo.ClassLifecycle{Setup: "Open", New: "missingFactory"}
	for _, host := range []xgo.Host{h, h.WithLifecycle(life)} {
		for _, files := range []map[string][]byte{plain, {"main.flow": []byte("var total int")}} {
			if p, plan, err := host.CompileProject(files); err == nil || p != nil || plan.Root.Name != "" {
				t.Fatalf("unexpected partial project %v %+v %v", p, plan, err)
			}
		}
	}
}

func TestClassFieldOptions(t *testing.T) {
	classes := &xgo.Classes{Root: xgo.Class{Name: "Workflow", Base: "Workflow"}}
	for _, life := range []xgo.ClassLifecycle{
		{New: "create", Setup: "Open", Fields: &xgo.ClassFields{}},
		{New: "create", Register: "register", Project: "record(s)"},
		{New: "create", Register: "register", Attach: "store.Attach"},
		{New: "create", Register: "register", Factory: "new project"},
		{New: "create", Register: "register", Fields: &xgo.ClassFields{
			Named: map[string]xgo.ClassField{"lib.Data": {Pointer: "Ptr", Clone: "Clone()"}},
		}},
	} {
		if _, err := life.Source(classes); err == nil {
			t.Errorf("accepted invalid lifecycle: %+v", life)
		}
	}
}
