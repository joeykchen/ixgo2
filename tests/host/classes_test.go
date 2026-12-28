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
 func Size()int {if doc.Rows==nil{return -1};return len(doc.Rows)}
 func Native()any{return doc.Rows[0].raw}
 `
	plan := &x.ClassPlan{
		Root:   x.Class{Name: "Document", Base: "DocumentBase", Fields: []x.ClassField{{Name: "total", Type: "int"}, {Name: "title", Type: "string"}}},
		Works:  []x.Class{{Name: "Row", Base: "RowBase", CanClone: true, Fields: []x.ClassField{{Name: "count", Type: "Counter", Pointer: "Address", Clone: "Copy"}, {Name: "value", Type: "any"}}}},
		Groups: []x.ClassGroup{{Field: "Rows", Class: "Row"}},
	}
	type object struct {
		row     *object
		main    func()
		fork    func(any)
		fields  map[string]any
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
		Register: func(native, self any, main func(), fork func(any), pairs ...any) {
			o := native.(*object)
			o.main, o.fork = main, fork
			o.fields = make(map[string]any)
			for i := 0; i < len(pairs); i += 2 {
				o.fields[pairs[i].(string)] = pairs[i+1]
			}
		},
		Group: func(root any, field, class string, publish func(int, func(int) any)) {
			if field != "Rows" || class != "Row" {
				t.Fatal(field, class)
			}
			root.(*object).publish = publish
		},
	}
	bindings := x.Bindings{
		"mount":   x.HostFunc[func(any, ...any)](model.Mount),
		"pointer": x.HostFunc[func(any) any](func(f x.CallFrame) { f.SetAny(0, f.ScalarPointer(0)) }),
	}
	p, err := (compiler.Options{Classes: plan}).CompileFiles(map[string]string{"class.go": source}, bindings)
	if err != nil {
		t.Fatal(err)
	}
	plan.Works[0].Fields[0].Name = "changed"
	data, err := x.MarshalEntryPoints(p, "Build", "Native", "Size")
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
		doc, independent := build(i), build(other)
		i.Classes().Root.Fields[0].Name = "changed"
		doc.main()
		doc.row.main()
		if *doc.fields["title"].(*string) != "ready" || *doc.fields["total"].(*int) != 2 || *independent.fields["total"].(*int) != 0 {
			t.Fatal("entry or instance storage mismatch")
		}
		child, grandchild := new(object), new(object)
		doc.row.fork(child)
		child.main()
		child.fork(grandchild)
		grandchild.main()
		for j, o := range []*object{doc.row, child, grandchild} {
			want := 41 + 101*j
			if *o.fields["count"].(*int) != want || *o.fields["value"].(*any) != want {
				t.Fatal("clone is detached from its immediate parent or field pointers", j)
			}
		}
		item := new(object)
		doc.publish(1, func(int) any { return item })
		if *item.fields["count"].(*int) != 0 || ixgotest.Invoke(t, i, "Native").Interface() != item {
			t.Fatal("group inherited live state")
		}
		doc.publish(0, nil)
		if ixgotest.Invoke(t, i, "Size").Int() != 0 || ixgotest.Invoke(t, other, "Size").Int() != -1 {
			t.Fatal("group leaked across instances")
		}
	}
}
