package xgo_test

import (
	"cmp"
	"go/ast"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
)

// vmWorkflow keeps the public XGo declaration and implements its native
// entry in a host. Its class handles survive only for the current instance.
func vmWorkflow(t *testing.T, model ixgo2.ClassModel, clone bool) (xgo.Host, string) {
	t.Helper()
	source := `package pipeline
type Workflow struct{ raw any }
type Step struct{ raw any; Restored bool }
func (w *Workflow) XgoNative() any {return w.raw}
func (w *Workflow) XgoAttach(v any){w.raw=v}
func (w *Workflow) Emit(n int){Record(n)}
func XGot_Workflow_Main(w any,steps ...any) { Mount(w,steps...) }
`
	if clone {
		source += `func (s *Step) XgoAttach(v any, cloned bool){s.raw=v;s.Restored=cloned}`
	} else {
		source += `func (s *Step) XgoAttach(v any){s.raw=v}`
	}
	h, p := workflowWithSource(t, source)
	path := p.PkgPaths[0]
	h.Bindings[path+".Mount"] = ixgo2.BindClasses(model)
	h.Bindings[path+".Record"] = func(int) {}
	return h, path
}

func TestClassLaunch(t *testing.T) {
	var constructed, launched int
	h, path := vmWorkflow(t, ixgo2.ClassModel{
		New: func(...string) any { constructed++; return 37 },
		Register: func(raw any, _ ixgo2.ClassInstance) {
			if raw != 37 {
				t.Fatalf("invalid handle %v", raw)
			}
		},
	}, false)
	h.Bindings[path+".Launch"] = ixgo2.HostFunc[func(any)](func(f ixgo2.CallFrame) {
		if v := f.Any(0); v != 37 {
			t.Fatalf("launcher received %v", v)
		}
		launched++
	})
	life := xgo.ClassLifecycle{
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

func TestLifecycleCompilePaths(t *testing.T) {
	h, _ := vmWorkflow(t, ixgo2.ClassModel{}, false)
	h = h.WithLifecycle(xgo.ClassLifecycle{Factory: "Build"})
	// Alternate project and ordinary sources on the same cached host.
	for _, name := range []string{"main.flow", "main.xgo", "main.flow"} {
		files := map[string][]byte{name: []byte("println 1")}
		p, match, err := h.CompileSnapshot(files)
		if err != nil || match == nil || !match(files) {
			t.Fatalf("compile %s: %v", name, err)
		}
		src, err := h.Frontend.AST(files)
		if err != nil {
			t.Fatal(err)
		}
		q, err := h.CompileAST(src)
		if err != nil {
			t.Fatal(err)
		}
		for _, program := range []*ixgo2.Program{p, q} {
			plan := program.Classes()
			if (plan != nil) != (name == "main.flow") || plan != nil && plan.Factory != "Build" {
				t.Fatalf("%s: unexpected plan %+v", name, plan)
			}
		}
	}
}

func TestClassLifecycle(t *testing.T) {
	items := make(map[int]ixgo2.ClassInstance)
	var publish func(int, func(int) any)
	h, _ := vmWorkflow(t, ixgo2.ClassModel{
		New: func(names ...string) any {
			if !slices.Equal(names, []string{"Double"}) {
				t.Fatalf("wrong work: %v", names)
			}
			return 8
		},
		Lookup: func(raw any, name string) any {
			if raw != 8 || name != "Double" {
				t.Fatalf("wrong prototype %v %s", raw, name)
			}
			return 0
		},
		Register: func(raw any, job ixgo2.ClassInstance) { items[raw.(int)] = job },
		Group: func(root any, field, class string, p func(int, func(int) any)) {
			if root != 8 || field != "Batch" || class != "Double" {
				t.Fatal(root, field, class)
			}
			publish = p
		},
	}, true)
	h = h.WithLifecycle(xgo.ClassLifecycle{Factory: "Build", CloneFlag: "Restored", Fields: &xgo.ClassFields{}})
	p, _, err := h.CompileProject(map[string][]byte{
		"main.flow":  []byte("var (\nBatch []*Double\ntotal int\n)\ntotal++\n"),
		"Double.job": []byte("var count int = 7\ncount++\ntotal++\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []*ixgo2.Program{p, ixgotest.Rebind(t, p, h.Bindings)} {
		clear(items)
		publish = nil
		run(t, q)
		if items[0] == nil || items[8] == nil || publish == nil {
			t.Fatal("missing attachments")
		}
		publish(1, func(int) any { return 1 })
		items[1].Run()
		*items[1].FieldPtr("count").(*int) = 23
		for _, n := range []int{2, 3} {
			if !items[n-1].Fork(n) {
				t.Fatal("failed to fork")
			}
			items[n].Run()
		}
		publish(1, func(int) any { return 4 })
		if items[4].ScriptObject() == items[1].ScriptObject() || items[0].ScriptObject() == items[1].ScriptObject() {
			t.Fatal("reused a published work")
		}
		for n, want := range map[int]int{1: 23, 2: 24, 3: 25} {
			if got := *items[n].FieldPtr("count").(*int); got != want {
				t.Fatal(n, got, want)
			}
		}
		if got := *items[8].FieldPtr("total").(*int); got != 3 {
			t.Fatal("lost group owner", got)
		}
	}
}

func TestClassLifecycleOptions(t *testing.T) {
	h, _ := vmWorkflow(t, ixgo2.ClassModel{}, false)
	for _, life := range []xgo.ClassLifecycle{{}, {Factory: "bad name"}, {Factory: "Start", Launch: "a.b.c"}, {Factory: "Start", CloneFlag: "base.flag"}} {
		if _, _, err := h.WithLifecycle(life).CompileProject(map[string][]byte{"main.flow": []byte("println 1")}); err == nil {
			t.Errorf("accepted invalid configuration: %+v", life)
		}
	}
}

func TestClassWorkArgs(t *testing.T) {
	h, path := vmWorkflow(t, ixgo2.ClassModel{
		New: func(names ...string) any {
			if !slices.Equal(names, []string{"Alpha", "Beta"}) {
				t.Fatal(names)
			}
			return 0
		},
		Lookup: func(_ any, name string) any { return name },
		Register: func(raw any, item ixgo2.ClassInstance) {
			if raw != 0 {
				item.Run()
			}
		},
	}, false)
	h.Frontend.GoxMod = []byte("xgo 1.8.0\nproject main.flow Workflow " + path + "\nclass *.job Step\n")
	var seen int
	h.Bindings[path+".Record"] = func(n int) { seen = n }
	h = h.WithLifecycle(xgo.ClassLifecycle{Factory: "Build", WorkArgs: true})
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
	items := make(map[int]ixgo2.ClassInstance)
	h, _ := vmWorkflow(t, ixgo2.ClassModel{
		New:      func(...string) any { return 0 },
		Lookup:   func(any, string) any { return 1 },
		Register: func(raw any, item ixgo2.ClassInstance) { items[raw.(int)] = item },
	}, true)
	h.Bindings["share"] = ixgo2.HostFunc[func(any) any](func(f ixgo2.CallFrame) { f.SetAny(0, f.ScalarPointer(0)) })
	life := xgo.ClassLifecycle{Factory: "Start", CloneFlag: "Restored", Fields: &xgo.ClassFields{Named: map[string]xgo.ClassField{"main.Private": {}, "main.Buffer": {Pointer: "Ptr", Clone: "Detach"}}}}
	p, plan, err := h.WithLifecycle(life).CompileProject(map[string][]byte{
		"main.flow": []byte(`var (
			total int
			amount float64
			title string
			active bool
			dynamic any
			signed int32
			custom Unit
			skip []byte
			hidden Private
		)
		total++
		signed -= 3
		custom++
		`),
		"Double.job": []byte("var (\ncount int = 7\ndata Alias\nskip []int\n)\ncount++\n"),
		"buffer.xgo": []byte(`package main
			type Unit int
			type Private int32
			type cell struct{ p *int }
			type Buffer struct{ cell }
			type Alias = Buffer
			func (b *Buffer) Ptr() any {
				if b.p==nil { b.p=new(int) }
				return share(b.p)
			}
			func (b *cell) Detach() { v:=*b.p; b.p=&v }
		`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Factory != "Start" || plan.Root.CanClone || len(plan.Root.Fields) != 7 || len(plan.Works) != 1 {
		t.Fatalf("unexpected lifecycle %+v", plan)
	}
	work := plan.Works[0]
	if work.Name != "Double" || !work.CanClone || len(work.Fields) != 2 || work.Fields[0].Type != "int" ||
		work.Fields[1].Name != "data" || work.Fields[1].Type != "main.Buffer" || work.Fields[1].Pointer != "Ptr" || work.Fields[1].Clone != "Detach" {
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
		clear(items)
		ixgotest.Run(t, q, plan.Factory)
		root := items[0]
		*root.FieldPtr("custom").(*int) = 11
		root.Run()
		if *root.FieldPtr("total").(*int) != 1 || *root.FieldPtr("signed").(*int32) != -3 ||
			*root.FieldPtr("custom").(*int) != 12 || root.FieldPtr("skip") != nil || root.FieldPtr("hidden") != nil {
			t.Fatal("invalid scalar selection")
		}
		parent := items[1]
		parent.Run()
		*parent.FieldPtr("count").(*int) = 20
		*parent.FieldPtr("data").(*int) = 7
		if !parent.Fork(2) {
			t.Fatal("failed to clone")
		}
		child := items[2]
		child.Run()
		if *child.FieldPtr("count").(*int) != 21 || *child.FieldPtr("data").(*int) != 7 {
			t.Fatal("clone lost fields")
		}
		*child.FieldPtr("data").(*int) = 9
		if *parent.FieldPtr("count").(*int) != 20 || *parent.FieldPtr("data").(*int) != 7 {
			t.Fatal("clone shares field storage")
		}
	}
}

func TestClassNumericAddresses(t *testing.T) {
	var root ixgo2.ClassInstance
	h, _ := vmWorkflow(t, ixgo2.ClassModel{
		New:      func(...string) any { return 1 },
		Register: func(_ any, item ixgo2.ClassInstance) { root = item },
	}, false)
	widths := map[string]any{
		"int": int(0), "int8": int8(0), "int16": int16(0), "int32": int32(0), "rune": rune(0),
		"uint": uint(0), "uint8": uint8(0), "byte": byte(0), "uint16": uint16(0), "uint32": uint32(0),
		"uintptr": uintptr(0), "float32": float32(0), "float64": float64(0),
	}
	if strconv.IntSize == 64 {
		widths["int64"], widths["uint64"] = int64(0), uint64(0)
	}
	var fields, body strings.Builder
	for _, typ := range slices.Sorted(maps.Keys(widths)) {
		fields.WriteString("n" + typ + " " + typ + "\n")
		body.WriteString("n" + typ + "++\n")
	}
	src := "var (\n" + fields.String() + ")\n" + body.String()
	life := xgo.ClassLifecycle{Factory: "Build", Fields: &xgo.ClassFields{}}
	p, _, err := h.WithLifecycle(life).CompileProject(map[string][]byte{"main.flow": []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []*ixgo2.Program{p, ixgotest.Rebind(t, p, h.Bindings)} {
		ixgotest.Run(t, q, life.Factory)
		for name, zero := range widths {
			addr := root.FieldPtr("n" + name)
			if reflect.TypeOf(addr) != reflect.PointerTo(reflect.TypeOf(zero)) {
				t.Fatalf("%s: expected *%T, got %T", name, zero, addr)
			}
			reflect.ValueOf(addr).Elem().Set(reflect.ValueOf(3).Convert(reflect.TypeOf(zero)))
		}
		root.Run()
		for name := range widths {
			v := reflect.ValueOf(root.FieldPtr("n" + name)).Elem()
			if v.Convert(reflect.TypeFor[int]()).Int() != 4 {
				t.Errorf("%s: want 4, got %v", name, v)
			}
		}
	}
}

func TestCompileProjectErrors(t *testing.T) {
	h, _ := workflow(t)
	plain := map[string][]byte{"main.xgo": []byte("println 1")}
	life := xgo.ClassLifecycle{Factory: "missingFactory"}
	for _, host := range []xgo.Host{h, h.WithLifecycle(life)} {
		for _, files := range []map[string][]byte{plain, {"main.flow": []byte("var total int")}} {
			if p, plan, err := host.CompileProject(files); err == nil || p != nil || plan.Root.Name != "" {
				t.Fatalf("unexpected partial project %v %+v %v", p, plan, err)
			}
		}
	}
}

func TestClassFieldOptions(t *testing.T) {
	h, _ := vmWorkflow(t, ixgo2.ClassModel{}, true)
	files := map[string][]byte{
		"main.flow":  []byte("var total int\ntotal++"),
		"Double.job": []byte("var b Buffer\ntotal++"),
		"buffer.xgo": []byte("type Buffer struct{ Address func() any }"),
	}
	for _, rule := range []xgo.ClassField{{Pointer: "MissingAddress"}, {Clone: "MissingCopy"}, {Pointer: "Address"}} {
		life := xgo.ClassLifecycle{Factory: "Build", CloneFlag: "Restored", Fields: &xgo.ClassFields{Named: map[string]xgo.ClassField{"main.Buffer": rule}}}
		want := "missing class method (*script.Buffer)." + cmp.Or(rule.Pointer, rule.Clone)
		if _, _, err := h.WithLifecycle(life).CompileProject(files); err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Fatalf("expected %q, got %v", want, err)
		}
	}
}
