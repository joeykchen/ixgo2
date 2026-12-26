package image_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

type cell struct{ n int }
type counter struct{ n int }
type itemList struct{ items []string }
type unit int
type point struct {
	X unit
	Y float64
}

func TestValueAdapters(t *testing.T) {
	const pkg = "example.org/store"
	const src = `
import "example.org/store"
func Register(func(any) any)
func Run(){
	Register(func(v any)any {
		switch t:=v.(type) {
		case store.Entry: return t.Inc()
		case store.Count:
			var zero store.Count
			return v==any(zero) && map[any]bool{zero:true}[v]
		case store.Items: return t
		case store.Position: t.X++; return t
		default: return v
		}
	})
}
`
	var call x.HostCallback
	bindings := x.Bindings{
		pkg: x.SourcePackage{"api.go": `package store
type Entry struct{native any}
type Count struct{native any}
type Items struct{native any}
type Position struct{X int;Y float64}
func (e Entry) Inc()Entry {return Entry{native:e.native.(int)+1}}
`},
		pkg + ".Entry":    x.WrappedType[cell](func(c cell) any { return c.n }, func(x any) cell { return cell{x.(int)} }),
		pkg + ".Items":    x.WrappedType[itemList](nil, nil),
		pkg + ".Count":    x.WrappedType[counter](nil, nil),
		pkg + ".Position": x.RecordType[point](),
		"Register":        x.HostFunc[func(func(any) any)](func(f x.CallFrame) { call = f.Callback(0) }),
	}
	p := ixgotest.Compile(t, src, bindings)
	data, err := x.MarshalEntryPoints(p, "Run")
	if err != nil {
		t.Fatal(err)
	}
	imports, err := x.BytecodeImports(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Entry", "Items", "Position"} {
		if !slices.Contains(imports, pkg+"."+name) {
			t.Errorf("missing %s in %v", name, imports)
		}
	}
	h := x.PublicationHost{Bindings: bindings, Entries: []string{"Run"}, Contracts: map[string]string{pkg + ".Entry": "v1"}}
	reloaded, manifest, err := h.Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []*x.Program{p, reloaded} {
		i := ixgotest.New(t, code)
		if _, err := i.CallOnce("Run"); err != nil {
			t.Fatal(err)
		}
		echo := func(v any) any { return call(x.Any(v))[0].Interface() }
		if got := echo(cell{41}); got != (cell{42}) {
			t.Errorf("entry %T %v", got, got)
		}
		if got := echo(point{3, 4.5}); got != (point{4, 4.5}) {
			t.Errorf("point %T %v", got, got)
		}
		list := itemList{[]string{"live"}}
		if got, ok := echo(list).(itemList); !ok || len(got.items) != 1 || &got.items[0] != &list.items[0] {
			t.Error("list did not retain backing storage")
		}
		if echo(counter{}) != true || echo(counter{1}) != false {
			t.Error("interface equality and map keys disagree")
		}
		if echo(nil) != nil || echo(9) != 9 {
			t.Error("unregistered value changed")
		}
	}
	h.Contracts[pkg+".Entry"] = "v2"
	if _, err := h.Load(data, manifest); err == nil {
		t.Error("changed conversion accepted")
	}
	for _, bad := range []any{nil, x.WrappedType[cell](nil, nil), x.WrappedType[point](nil, nil), x.RecordType[cell](), x.WrappedType[cell](nil, func(any) cell { return cell{} })} {
		bindings[pkg+".Entry"] = bad
		if _, err := (x.LoadOptions{}).LoadBytecode(data, bindings); err == nil {
			t.Errorf("loaded invalid bridge %#v", bad)
		}
	}
}

// Reading an element of a shared []any may require a native conversion.
// Speculating that every non-script input misses the interface would skip
// Project, and a speculative conversion would invoke the adapter twice.
func TestNativeProjection(t *testing.T) {
	const src = `
import _ "example.org/store"
func consume(any)any
func project(v any) any {
	if p,ok:=v.(interface{ Project() any });ok{return p.Project()}
	return v
}
func adapt(v any) any {return consume(project(v))}
func Run(items []any) any {return adapt(items[0])}
func Single(v any) any {return adapt(v)}
`
	var packed int
	h := x.Bindings{
		"example.org/store": x.SourcePackage{"s.go": `package store
type Entry struct{native any}
func (v Entry) Project() any {
	if next,ok:=v.native.(interface{ Transform() int });ok{return next.Transform()}
	return v.native
}
func Unused()
func (v Entry) Extra() {Unused()}
type Wrong struct{native any}
func (v Wrong) Project() int {return 0}
type Next struct{X int; Y float64}
func (v Next) Transform() int {return v.X+1}`},
		"example.org/store.Unused": func() { panic("unreachable method") },
		"example.org/store.Wrong":  x.WrappedType[counter](nil, nil),
		"example.org/store.Entry":  x.WrappedType[cell](func(c cell) any { packed++; return point{X: unit(c.n - 1)} }, func(x any) cell { return cell{int(x.(point).X) + 1} }),
		"example.org/store.Next":   x.RecordType[point](),
		"consume":                  x.HostFunc[func(any) any](func(f x.CallFrame) { f.SetAny(0, f.Any(0)) }),
	}
	p := ixgotest.Compile(t, src, h)
	data, err := x.MarshalEntryPoints(p, "Run", "Single")
	if err != nil {
		t.Fatal(err)
	}
	imports, err := x.BytecodeImports(data)
	if err != nil || !slices.Contains(imports, "example.org/store.Entry") || !slices.Contains(imports, "example.org/store.Next") ||
		slices.Contains(imports, "example.org/store.Wrong") || slices.Contains(imports, "example.org/store.Unused") {
		t.Fatalf("interface imports %v: %v", imports, err)
	}
	q, err := (x.LoadOptions{}).LoadBytecode(data, h)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []*x.Program{p, q} {
		i := ixgotest.New(t, code)
		packed = 0
		if got, err := i.CallOnce("Single", x.Any(cell{43})); err != nil || got.Interface() != 43 || packed != 1 {
			t.Fatalf("direct input %v %v, conversions %d", got, err, packed)
		}
		packed = 0
		for want, input := range []any{42, cell{42}, cell{42}} {
			got, err := i.CallOnce("Run", x.Anys([]any{input}))
			if err != nil || got.Interface() != 42 || packed != want {
				t.Fatalf("%T: %v, %v, conversions %d, want %d", input, got, err, packed, want)
			}
		}
	}
}

func TestValueAdapterLayouts(t *testing.T) {
	const src = `package main
import "example.org/store"
func Use() any { return store.Entry{} }
`
	type dynamic struct{ X any }
	for _, tc := range []struct {
		fields  string
		binding any
		want    string
	}{
		{"native string", x.WrappedType[cell](nil, nil), "invalid wrapped type"},
		{"Native any", x.WrappedType[cell](nil, nil), "invalid wrapped type"},
		{"native any; x int", x.WrappedType[cell](nil, nil), "invalid wrapped type"},
		{"X any", x.RecordType[dynamic](), "invalid value field"},
		{"X int; Y int", x.RecordType[point](), "invalid value layout"},
		{"X int; Y float64", x.WrappedType[int](nil, nil), "invalid wrapped type"},
	} {
		b := x.Bindings{"example.org/store": x.SourcePackage{"s.go": "package store; type Entry struct{" + tc.fields + "}"}, "example.org/store.Entry": tc.binding}
		if _, err := compiler.Compile("main.go", src, b); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %s", tc.fields, err, tc.want)
		}
	}
	b := x.Bindings{
		"example.org/store":       x.SourcePackage{"s.go": "package store; type Entry struct{native any}; type Other struct{native any}"},
		"example.org/store.Entry": x.WrappedType[cell](nil, nil),
		"example.org/store.Other": x.WrappedType[cell](nil, nil),
	}
	if _, err := compiler.Compile("main.go", src+"func Other() any {return store.Other{}}", b); err == nil || !strings.Contains(err.Error(), "ambiguous type binding") {
		t.Errorf("duplicate type: %v", err)
	}
}

func TestValueAdapterBorrow(t *testing.T) {
	const src = `import "example.org/store"
func Borrow(any) bool
func Run() bool {
	item:=store.New()
	if !Borrow(item)||Borrow(&item)||Borrow([]store.Items{item}) { return false }
	values:=[]any{item}
	if !Borrow(values) { return false }
	if _,ok:=values[0].(store.Items);!ok{return false}
	return Borrow(values[0])
}`
	var calls int
	h := x.Bindings{
		"example.org/store":       x.SourcePackage{"s.go": "package store; type Items struct{native any}; func New() Items{return Items{}}"},
		"example.org/store.Items": x.WrappedType[itemList](nil, nil),
		"Borrow": x.HostFunc[func(any) bool](func(f x.CallFrame) {
			err := f.WithNative(0, func(v any) error {
				calls++
				switch x := v.(type) {
				case itemList:
					if calls == 3 && !slices.Equal(x.items, []string{"updated"}) {
						t.Error("lost replacement", x)
					}
				case []any:
					if _, ok := x[0].(itemList); !ok {
						t.Errorf("element has type %T", x[0])
					}
					x[0] = itemList{[]string{"updated"}}
				default:
					t.Errorf("borrowed %T", v)
				}
				return nil
			})
			f.SetBool(0, err == nil)
		}),
	}
	p := ixgotest.Compile(t, src, h)
	data := ixgotest.Marshal(t, p)
	q, err := (x.LoadOptions{}).LoadBytecode(data, h)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []*x.Program{p, q} {
		calls = 0
		v, err := ixgotest.New(t, code).CallOnce("Run")
		if err != nil || !v.Bool() || calls != 3 {
			t.Fatalf("borrow=%v, %v, calls=%d", v, err, calls)
		}
	}
}
