package host_test

import (
	"context"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// This host knows only its native storage. The methods referenced by
// the plan are deliberately unreachable from ordinary script calls.
func TestClassPlanExecution(t *testing.T) {
	const source = `package main
 type DocumentBase struct{ raw any }
 func (b *DocumentBase) XgoAttach(raw any) { b.raw=raw }
 type RowBase struct { raw any; cloned bool }
 func (b *RowBase) XgoAttach(raw any, cloned bool){ b.raw,b.cloned=raw,cloned }
 type Counter struct { n int; weight float64; active bool }
 func (c *Counter) Address() any { return pointer(&c.n) }
 func (c *Counter) Copy(){ c.n+=100 }
 type Document struct{DocumentBase; Rows []*Row; total int; title string}
 type Payload struct{ p *int }
 func (b *Payload) Detach(){ n:=*b.p; b.p=&n }
 type Row struct{RowBase; *Document; count Counter; value any; data Payload; id, ratio, flag Counter}
 func (d *Document) MainEntry(){d.total++; d.title="ready"}
 func (r *Row) Main(){ if !r.cloned {r.count.n=40}; r.count.n++;r.total++;r.value=r.count.n }
 func unused() int{return 1}
 var doc *Document
 func Build() any {
   doc=new(Document)
   n:=7
   mount(doc,&Row{Document:doc,data:Payload{&n},
     id:Counter{n:7},ratio:Counter{weight:1.5},flag:Counter{active:true}})
   n=20
   return doc.raw
 }
 func Receivers() []any {return []any{new(Document), new(Row)}}
 func Copies() bool {
   for _, r:=range doc.Rows {
     if r.id.n!=207 || r.ratio.n!=200 || r.flag.n!=200 || r.count.n!=0 {return false}
   }
   return true
 }
 func Independent() bool {
   a,b:=doc.Rows[0].data.p,doc.Rows[1].data.p
   *a++
   return *a==8 && *b==7
 }
 func Size()int {if doc.Rows==nil{return -1};return len(doc.Rows)}
 func Native()any{return doc.Rows[0].raw}
 `
	plan := &x.ClassPlan{
		Root:   x.Class{Name: "Document", Base: "DocumentBase", Fields: []x.ClassField{{Name: "total", Type: "int"}, {Name: "title", Type: "string"}}},
		Works:  []x.Class{{Name: "Row", Base: "RowBase", CanClone: true, Fields: []x.ClassField{{Name: "count", Type: "Counter", Pointer: "Address", Clone: "Copy"}, {Name: "value", Type: "any"}, {Name: "data", Type: "main.Payload", Clone: "Detach"}}}},
		Groups: []x.ClassGroup{{Field: "Rows", Class: "Row"}},
	}
	for _, name := range []string{"id", "ratio", "flag"} {
		plan.Works[0].Fields = append(plan.Works[0].Fields, x.ClassField{Name: name, Type: "main.Counter", Clone: "Copy"})
	}
	type object struct {
		row *object
		x.ClassInstance
		publish func(int, func(int) any)
	}
	model := x.ClassModel{
		New: func(names ...string) any {
			if len(names) != 1 || names[0] != "Row" {
				t.Fatal(names)
			}
			names[0] = "changed"
			return &object{row: new(object)}
		},
		Lookup: func(root any, name string) any {
			if name != "Row" {
				t.Fatal(name)
			}
			return root.(*object).row
		},
		Register: func(native any, instance x.ClassInstance) { native.(*object).ClassInstance = instance },
		Group: func(root any, field, class string, publish func(int, func(int) any)) {
			if field != "Rows" || class != "Row" {
				t.Fatal(field, class)
			}
			root.(*object).publish = publish
		},
	}
	addresses := 0
	bindings := x.Bindings{
		"mount":   x.BindClasses(model),
		"pointer": x.HostFunc[func(any) any](func(f x.CallFrame) { addresses++; f.SetAny(0, f.ScalarPointer(0)) }),
	}
	p, err := (compiler.Options{Classes: plan}).CompileFiles(map[string]string{"class.go": source}, bindings)
	if err != nil {
		t.Fatal(err)
	}
	plan.Works[0].Fields[0].Name = "changed"
	data, err := x.MarshalEntryPoints(p, "Build", "Native", "Size", "Receivers", "Independent", "Copies")
	if err != nil {
		t.Fatal(err)
	}
	q, err := (x.LoadOptions{}).LoadBytecode(data, bindings)
	if err != nil {
		t.Fatal(err)
	}
	if q.HasFunction("unused") {
		t.Fatal("retained an unrelated function")
	}
	for _, prog := range []*x.Program{p, q} {
		i := ixgotest.New(t, prog)
		other := ixgotest.New(t, prog)
		build := func(i *x.Instance) *object { return ixgotest.Invoke(t, i, "Build").Interface().(*object) }
		addresses = 0
		doc, independent := build(i), build(other)
		if addresses != 2 {
			t.Fatal("address methods must run once at attachment", addresses)
		}
		if doc.row.FieldPtr("count") != doc.row.FieldPtr("count") || addresses != 2 {
			t.Fatal("lookup must reuse the attached address")
		}
		i.Classes().Root.Fields[0].Name = "changed"
		if doc.FieldPtr("unknown") != nil || doc.Fork(new(object)) || doc.ScriptObject() == independent.ScriptObject() {
			t.Fatal("invalid project identity or capabilities")
		}
		doc.Run()
		doc.row.Run()
		if *doc.FieldPtr("title").(*string) != "ready" || *doc.FieldPtr("total").(*int) != 2 || *independent.FieldPtr("total").(*int) != 0 {
			t.Fatal("entry or instance storage mismatch")
		}
		child, grandchild := new(object), new(object)
		doc.row.Fork(child)
		child.Run()
		child.Fork(grandchild)
		grandchild.Run()
		for j, o := range []*object{doc.row, child, grandchild} {
			want := 41 + 101*j
			if *o.FieldPtr("count").(*int) != want || *o.FieldPtr("value").(*any) != want {
				t.Fatal("clone is detached from its immediate parent or field pointers", j)
			}
		}
		item := new(object)
		doc.publish(1, func(int) any { return item })
		if *item.FieldPtr("count").(*int) != 0 || ixgotest.Invoke(t, i, "Native").Interface() != item {
			t.Fatal("group inherited live state")
		}
		if addresses != 5 {
			t.Fatal("unexpected address calls for clones and groups", addresses)
		}
		for range 2 {
			doc.publish(2, func(int) any { return new(object) })
			// Detach initialized handles on capture and publication.
			// Leave the zero counter untouched until it is attached.
			if !ixgotest.Invoke(t, i, "Copies").Bool() {
				t.Fatal("wrong scalar copy hooks for the group template or members")
			}
			if !ixgotest.Invoke(t, i, "Independent").Bool() {
				t.Fatal("group shares managed state with its prototype, template or sibling")
			}
		}
		doc.publish(0, nil)
		if ixgotest.Invoke(t, i, "Size").Int() != 0 || ixgotest.Invoke(t, other, "Size").Int() != -1 {
			t.Fatal("group leaked across instances")
		}

		// A host can reuse the argument slice while running its factory.
		// Both the prototype and the group must use the validated object.
		independent.row.Run()
		args := ixgotest.Invoke(t, i, "Receivers").Anys()
		row := args[1]
		fresh := &object{row: new(object)}
		direct := model
		direct.New = func(...string) any {
			args[1] = independent.row.ScriptObject()
			return fresh
		}
		i.ClassRuntime().Mount(direct, args[0], args[1:])
		if fresh.row.ScriptObject() != row {
			t.Fatal("mount reread the work slice after native construction")
		}
		fresh.publish(1, func(int) any { return item })
		if *item.FieldPtr("count").(*int) != 0 {
			t.Fatal("group used a substituted prototype")
		}
	}
}

// A zero fixed array has backing storage, even when it has no elements.
// A non-nil slice with the same contents still owns data that must detach.
func TestClassGroupCopyLayout(t *testing.T) {
	const source = `package main
type Doc struct{ Root; Rows []*Row }
type Root struct{}
func (*Root) XgoAttach(any){}
func (*Doc) MainEntry(){}
type Base struct{ raw any }
func (b *Base) XgoAttach(raw any, cloned bool){ b.raw=raw }
type Handle struct {
    calls int
    pad [0]byte
    ids [2][2]int
    pairs [1]struct{ id int }
    data []int
}
func (h *Handle) Copy() {
    h.calls++
    if h.data != nil { h.data = append([]int{}, h.data...) }
}
type Serial int
func (s *Serial) Copy() { *s++ }
type Resource struct { slots [2]*int }
func (r *Resource) Detach() {
    n:=*r.slots[0]
    r.slots[0]=&n
}
type Row struct {
    Base
    serial Serial
    blank, ids, pairs, empty, data Handle
    missing, used Resource
}
func (*Row) Main(){}
var doc Doc
func Build() {
    n:=7
    row:=&Row{serial:9,empty:Handle{data:[]int{}},data:Handle{data:make([]int,4)}}
    p:=&row.blank.ids[0][0]
    *p=0
    row.ids.ids[1][1]=8
    row.pairs.pairs[0].id=5
    row.used.slots[0]=&n
    mount(&doc,row)
    n=20
    row.data.data[0]=30
}
func Check() bool {
    for j, r:=range doc.Rows {
        if r.raw!=j {return false}
        if r.serial!=11 || r.blank.calls!=0 || r.missing.slots[0]!=nil {return false}
        if r.ids.calls!=2 || r.pairs.calls!=2 || r.empty.calls!=2 || r.data.calls!=2 {return false}
        if *r.used.slots[0]!=7 || r.data.data[0]!=0 {return false}
        *r.used.slots[0]=9
        r.data.data[0]=1
    }
    return len(doc.Rows)==2
}`
	row := x.Class{Name: "Row", Base: "Base", CanClone: true,
		Fields: []x.ClassField{{Name: "serial", Type: "main.Serial", Clone: "Copy"}},
	}
	for _, name := range []string{"blank", "ids", "pairs", "empty", "data"} {
		row.Fields = append(row.Fields, x.ClassField{Name: name, Type: "main.Handle", Clone: "Copy"})
	}
	for _, name := range []string{"missing", "used"} {
		row.Fields = append(row.Fields, x.ClassField{Name: name, Type: "main.Resource", Clone: "Detach"})
	}
	plan := &x.ClassPlan{Root: x.Class{Name: "Doc", Base: "Root"}, Works: []x.Class{row}, Groups: []x.ClassGroup{{Field: "Rows", Class: "Row"}}}
	var publish func(int, func(int) any)
	at := func(j int) any { return j }
	model := x.ClassModel{
		New:      func(...string) any { return 1 },
		Lookup:   func(any, string) any { return 2 },
		Register: func(any, x.ClassInstance) {},
		Group: func(_ any, _, _ string, send func(int, func(int) any)) {
			publish = send
			publish(2, at) // Run copy and attach hooks while Mount is active.
		},
	}
	bindings := x.Bindings{"mount": x.BindClasses(model)}
	p, err := (compiler.Options{Classes: plan}).CompileFiles(map[string]string{"class.go": source}, bindings)
	if err != nil {
		t.Fatal(err)
	}
	data, err := x.MarshalEntryPoints(p, "Build", "Check")
	if err != nil {
		t.Fatal(err)
	}
	q, err := (x.LoadOptions{}).LoadBytecode(data, bindings)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, q, ixgotest.Rebind(t, q, bindings)} {
		i := ixgotest.New(t, prog)
		ixgotest.Invoke(t, i, "Build")
		for j := range 3 {
			if j != 0 {
				publish(2, at)
			}
			if !ixgotest.Invoke(t, i, "Check").Bool() {
				t.Fatal("wrong group attachment, copy count or backing storage")
			}
		}
	}
}

// Mount must honor the storage already published by a script initializer.
func TestClassFieldOwnership(t *testing.T) {
	const source = `package main
 type Base struct{ raw any }
 func (b *Base) XgoAttach(raw any){ b.raw=raw }
 type Document struct{ Base; watched, typed, shared any }
 func (*Document) MainEntry(){}
 func Build() {
   d:=&Document{watched:1,typed:2,shared:3}
   expose(&d.watched,&d.typed,&d.shared)
   mount(d)
   d.watched,d.typed,d.shared=4,5,6
 }`
	var log valueLog
	var typed *int
	var shared *any
	var doc x.ClassInstance
	model := x.ClassModel{
		New:      func(...string) any { return 1 },
		Register: func(_ any, instance x.ClassInstance) { doc = instance },
	}
	bindings := x.Bindings{
		"mount": x.BindClasses(model),
		"expose": x.HostFunc[func(any, any, any)](func(f x.CallFrame) {
			f.WatchAny(0, &log)
			typed = x.ValuePointer(f, 1, func(v any) int { return v.(int) }, func(v int) any { return v })
			shared = f.ScalarPointer(2).(*any)
		}),
	}
	plan := &x.ClassPlan{Root: x.Class{Name: "Document", Base: "Base", Fields: []x.ClassField{
		{Name: "watched", Type: "any"}, {Name: "typed", Type: "any"}, {Name: "shared", Type: "any"},
	}}}
	p, err := (compiler.Options{Classes: plan}).CompileFiles(map[string]string{"class.go": source}, bindings)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, bindings)} {
		log, doc, typed, shared = nil, nil, nil, nil
		ixgotest.Invoke(t, ixgotest.New(t, prog), "Build")
		if doc.FieldPtr("watched") != nil || doc.FieldPtr("typed") != nil {
			t.Error("mount published a writable *any for a watched or typed field")
		}
		if len(log) != 2 || log[0] != 1 || log[1] != 4 || typed == nil || *typed != 5 {
			t.Fatalf("lost observer or typed storage: log=%v, typed=%v", log, typed)
		}
		if doc.FieldPtr("shared") != shared || shared == nil || *shared != 6 {
			t.Error("mount did not preserve the published address")
		}
	}
}

// Synchronous lifecycle methods are part of the entry invocation. The
// callback scheduler only owns calls retained after the host returns.
func TestClassMountBudget(t *testing.T) {
	const src = `package main
 type Base struct{ value int }
 func (b *Base) XgoAttach(raw any) {
   begin()
   for n:=0; n<4096; n++ {b.value++}
 }
 type Doc struct{ Base }
 func (d *Doc) MainEntry(){d.value++}
 func Build() int {d:=new(Doc); mount(d); return d.value}`
	var registered x.ClassInstance
	var begin func()
	model := x.ClassModel{
		New:      func(...string) any { return 1 },
		Register: func(_ any, instance x.ClassInstance) { registered = instance },
	}
	host := x.Bindings{
		"mount": x.BindClasses(model),
		"begin": func() { begin() },
	}
	plan := &x.ClassPlan{Root: x.Class{Name: "Doc", Base: "Base"}}
	p, err := (compiler.Options{Classes: plan}).CompileFiles(map[string]string{"doc.go": src}, host)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, host)} {
		i := ixgotest.New(t, prog)
		i.SetCallbackYield(1, func() bool { t.Error("mount borrowed a retained callback budget"); return false })
		f := ixgotest.Bind(t, i, "Build")
		f.Budget = 100
		calls := 0
		begin = func() { calls++ }
		registered = nil
		v, err := f.Call()
		if err != x.ErrBudget || registered != nil || calls != 1 {
			t.Fatalf("first slice: %v, registered=%v, calls=%d", err, registered != nil, calls)
		}
		for n := 0; err == x.ErrBudget && n < 2000; n++ {
			v, err = f.Resume()
		}
		if err != nil || v.Int() != 4096 || registered == nil || calls != 1 {
			t.Fatalf("resumed mount: %v %v, calls=%d", v, err, calls)
		}

		ctx, cancel := context.WithCancel(context.Background())
		registered = nil
		begin = cancel
		f.Budget = x.DefaultBudget
		_, err = f.CallContext(ctx)
		cancel()
		if err != context.Canceled || registered != nil {
			t.Fatalf("cancelled mount: %v, registered=%v", err, registered != nil)
		}
	}
}

// A stopping host must not revive the script or publish native objects.
// Once it has returned, callbacks retained by the host are usable again.
func TestClassMountCleanup(t *testing.T) {
	const src = `package main
 type Base struct{ n int }
 func (*Base) XgoAttach(any){}
 type Doc struct{ Base; Rows []*Row }
 func (d *Doc) MainEntry(){ tick(); for n:=0; n<4096; n++ {d.n++} }
 type Item struct{}
 func (*Item) XgoAttach(any,bool){}
 type Row struct{Item}
 func (*Row) Main(){}
 func Build(){save(func(n int)int{tick();return n}); mount(new(Doc),new(Row))}`
	var saved func(int) int
	var i *x.Instance
	var doc, row x.ClassInstance
	var publish func(int, func(int) any)
	var cancel context.CancelFunc
	var events []string
	at := func(int) any { events = append(events, "at"); return "item" }
	var model x.ClassModel
	model = x.ClassModel{
		New:    func(...string) any { return "doc" },
		Lookup: func(any, string) any { return "row" },
		Group:  func(_ any, _, _ string, send func(int, func(int) any)) { publish = send },
		Register: func(native any, inst x.ClassInstance) {
			events = append(events, native.(string))
			if row != nil {
				return
			}
			switch native {
			case "doc":
				doc = inst
			case "row":
				row = inst
				defer func() {
					events = append(events, "cleanup")
					if saved(1) != 0 || row.Fork("child") {
						t.Error("callback or fork ran during cleanup")
					}
					doc.Run()
					publish(1, at)
					i.ClassRuntime().Mount(model, doc.ScriptObject(), []any{row.ScriptObject()})
				}()
				doc.Run()
			}
		},
	}
	bindings := x.Bindings{
		"save":  func(cb func(int) int) { saved = cb },
		"mount": x.BindClasses(model),
		"tick": func() {
			events = append(events, "tick")
			if cancel != nil {
				cancel()
			}
		},
	}
	plan := &x.ClassPlan{
		Root:   x.Class{Name: "Doc", Base: "Base"},
		Works:  []x.Class{{Name: "Row", Base: "Item", CanClone: true}},
		Groups: []x.ClassGroup{{Field: "Rows", Class: "Row"}},
	}
	p, err := (compiler.Options{Classes: plan}).CompileFiles(map[string]string{"doc.go": src}, bindings)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, bindings)} {
		for _, useContext := range []bool{false, true} {
			i = ixgotest.New(t, prog)
			f := ixgotest.Bind(t, i, "Build")
			events, row = nil, nil
			if useContext {
				var ctx context.Context
				ctx, cancel = context.WithCancel(context.Background())
				_, err = f.CallContext(ctx)
				cancel()
				cancel = nil
				if err != context.Canceled {
					t.Fatal(err)
				}
			} else {
				f.Budget = 100
				if _, err := f.Call(); err != x.ErrBudget {
					t.Fatal(err)
				}
				if err := f.Cancel(); err != nil {
					t.Fatal(err)
				}
			}
			if !slices.Equal(events, []string{"doc", "row", "tick", "cleanup"}) {
				t.Errorf("context=%t: unexpected events during cancellation %v", useContext, events)
			}
			events = nil
			doc.Run()
			publish(1, at)
			if saved(1) != 1 || !row.Fork("later") || !slices.Equal(events, []string{"tick", "at", "item", "tick", "later"}) {
				t.Errorf("retained calls after cleanup: %v", events)
			}
		}
	}
}
