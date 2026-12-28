package host_test

import (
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
 type Counter struct { n int }
 func (c *Counter) Address() any { return pointer(&c.n) }
 func (c *Counter) Copy(){ c.n+=100 }
 type Document struct{DocumentBase; Rows []*Row; total int; title string}
 type Row struct{RowBase; *Document; count Counter; value any}
 func (d *Document) MainEntry(){d.total++; d.title="ready"}
 func (r *Row) Main(){ if !r.cloned {r.count.n=40}; r.count.n++;r.total++;r.value=r.count.n }
 func unused() int{return 1}
 var doc *Document
 func Build() any {
   doc=new(Document)
   mount(doc,&Row{Document:doc})
   return doc.raw
 }
 func Receivers() []any {return []any{new(Document), new(Row)}}
 func Size()int {if doc.Rows==nil{return -1};return len(doc.Rows)}
 func Native()any{return doc.Rows[0].raw}
 `
	plan := &x.ClassPlan{
		Root:   x.Class{Name: "Document", Base: "DocumentBase", Fields: []x.ClassField{{Name: "total", Type: "int"}, {Name: "title", Type: "string"}}},
		Works:  []x.Class{{Name: "Row", Base: "RowBase", CanClone: true, Fields: []x.ClassField{{Name: "count", Type: "Counter", Pointer: "Address", Clone: "Copy"}, {Name: "value", Type: "any"}}}},
		Groups: []x.ClassGroup{{Field: "Rows", Class: "Row"}},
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
		"mount":   x.HostFunc[func(any, ...any)](model.Mount),
		"pointer": x.HostFunc[func(any) any](func(f x.CallFrame) { addresses++; f.SetAny(0, f.ScalarPointer(0)) }),
	}
	p, err := (compiler.Options{Classes: plan}).CompileFiles(map[string]string{"class.go": source}, bindings)
	if err != nil {
		t.Fatal(err)
	}
	plan.Works[0].Fields[0].Name = "changed"
	data, err := x.MarshalEntryPoints(p, "Build", "Native", "Size", "Receivers")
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
