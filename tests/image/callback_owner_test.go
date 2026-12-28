package image_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

type mounted struct{ self any }

var _ x.CallbackOwner = (*mounted)(nil)

func (m *mounted) IXGoScriptObject() any {
	if m == nil {
		return nil
	}
	return m.self
}

func TestCallbackOwner(t *testing.T) {
	const src = `
	type Entry struct{ Count int }
	func Bind(any,func(any) int)
	func Run(){
		item:=&Entry{}
		Bind(item,func(v any) int{
			switch entry:=v.(type) {
			case *Entry:
				if entry!=item {return -1}
				entry.Count++
				return entry.Count
			case int:
				return entry
			}
			return 0
		})
	}
	func Direct(v any)bool{ _,ok:=v.(*Entry); return ok }
	`
	var owner *mounted
	var deliver x.HostCallback
	b := x.Bindings{"Bind": x.HostFunc[func(any, func(any) int)](func(f x.CallFrame) {
		owner = &mounted{self: f.Any(0)}
		deliver = f.Callback(1)
		if n := deliver(x.Any(owner))[0].Int(); n != 1 {
			panic("lost synchronous owner")
		}
	})}
	p := ixgotest.Compile(t, src, b)
	q := ixgotest.Rebind(t, p, b)
	var previous *mounted
	for _, code := range []*x.Program{p, p, q, q} {
		i := ixgotest.New(t, code)
		if _, err := i.CallOnce("Run"); err != nil {
			t.Fatal(err)
		}
		original := owner.self
		check := func(v any, want int) {
			t.Helper()
			if got := deliver(x.Any(v))[0].Int(); got != want {
				t.Fatalf("got %d for %T, want %d", got, v, want)
			}
		}
		check(owner, 2)
		check(previous, 0)
		check(64, 64)
		check(nil, 0)
		owner.self = nil
		check(owner, 0)
		owner.self = 12
		check(owner, 0)
		owner.self = original
		check(owner, 3)
		if v, e := i.CallOnce("Direct", x.Any(owner)); e != nil || v.Bool() {
			t.Fatalf("direct input changed: %v, %v", v, e)
		}
		previous = owner
	}
}

func TestListenerOwner(t *testing.T) {
	type key int64
	var owner *mounted
	var press func(key)
	var send func(string, *mounted)
	b := x.Bindings{
		"register": x.HostFunc[func(any, func(int64), func(string, any))](func(f x.CallFrame) {
			owner = &mounted{self: f.Any(0)}
			press = x.HostListener(f, 1, func(k key) x.Value { return x.Int64(int64(k)) })
			send = x.HostListener2(f, 2, x.String, func(v *mounted) x.Value { return x.Any(v) })
			if press != nil {
				press(3)
				send("outer", owner)
			}
		}),
		"again": func() { send("inner", owner) },
	}
	p := ixgotest.Compile(t, `
	type Entry struct{ Count int }
	var item = &Entry{}
	func install(){
		register(item,func(k int64){item.Count+=int(k)},func(name string, v any){
			if v != item {return}
			if name=="outer" {again()}
			if name=="inner" {item.Count++}
			if name=="outer" && v==item {item.Count+=10}
		})
	}
	func count() int {return item.Count}
	func empty(){register(nil,nil,nil)}`, b)
	var previous *mounted
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		i := ixgotest.New(t, prog)
		ixgotest.Invoke(t, i, "install")
		press(5)
		send("outer", previous)
		send("outer", owner)
		if got := ixgotest.Invoke(t, i, "count").Int(); got != 30 {
			t.Fatalf("lost listener argument or owner, got %d", got)
		}
		previous = owner
		ixgotest.Invoke(t, i, "empty")
		if press != nil || send != nil {
			t.Fatal("non-nil listener for nil function")
		}
	}
}

func TestHostResultOwner(t *testing.T) {
	const src = `
	type Entry struct{ Count int }
	func Attach(any)
	func Read() any
	func Pair(any, any) any
	func Lookup(any) (any, error)
	func Mixed() (int, any, any, error)
	func Current() (int, any)
	func Visit(func()) any
	func Later() any
	func Indirect(read func(any, any) any) bool { return read(nil, nil) == item }
	func Unused(f func(int) int) {}
	func Through(v any) any { return Pair(v, 1) }
	type Holder struct { Peer any }
	func (h *Holder) Store(v any) { h.Peer = Pair(h.Peer, v) }
	var item = &Entry{}
	func Mount() { Attach(item) }
	func Check() int {
		n, first, last, err := Mixed()
		if n != 7 || err != nil { panic("changed other results") }
		nested := Visit(func(){ if Read() != item { panic("nested call") } })
		peer, err := Lookup(nil)
		if err != nil { panic(err) }
		var h Holder
		h.Store(nil)
		for index, v := range []any{Read(), Pair(nil, nil), Through(nil), first, last, Visit(nil), nested, Later(), peer, h.Peer} {
			if v != item { return -index-1 }
			v.(*Entry).Count++
		}
		return item.Count
	}
	func IsEntry() bool { _, ok := Read().(*Entry); return ok }
	func IsCurrent() bool {
		n, v := Current()
		if n != 7 { panic("changed scalar result") }
		return v == item
	}
	`
	var owner *mounted
	ready := make(chan struct{})
	close(ready)
	b := x.Bindings{
		"Attach": x.HostFunc[func(any)](func(f x.CallFrame) { owner = &mounted{self: f.Any(0)} }),
		"Read":   x.HostFunc[func() any](func(f x.CallFrame) { f.SetAny(0, owner) }),
		"Current": x.HostFuncWithContext[func() (int, any)](func(_ any, f x.CallFrame) {
			f.SetInt(0, 7)
			f.SetAny(1, owner)
		}),
		"Pair":   func(any, any) any { return owner },
		"Lookup": func(any) (any, error) { return owner, nil },
		"Later": x.HostAsync[func() any](func(f x.CallFrame) {
			f.Suspend(ready, func(f x.CallFrame) { f.SetAny(0, owner) })
		}),
		"Mixed": x.HostFunc[func() (int, any, any, error)](func(f x.CallFrame) {
			f.SetInt(0, 7)
			f.SetAny(1, owner)
			f.SetAny(2, owner)
			f.SetError(3, nil)
		}),
		"Visit": x.HostFunc[func(func()) any](func(f x.CallFrame) {
			if visit := f.Callback(0); visit != nil {
				visit()
			}
			f.SetAny(0, owner)
		}),
	}
	p := ixgotest.Compile(t, src, b)
	data, err := x.MarshalEntryPoints(p, "IsEntry", "IsCurrent", "Mount", "Indirect", "Check")
	if err != nil {
		t.Fatal(err)
	}
	closed, err := (x.LoadOptions{}).LoadBytecode(data, b)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []*x.Program{p, ixgotest.Rebind(t, p, b), closed} {
		i := ixgotest.New(t, code)
		if _, err := i.BindCallback(func(n int) int { return n }); (err == nil) != code.HasFunction("Unused") {
			t.Fatalf("callback availability differs from its declaring function: %v", err)
		}
		// Reuse the stack so both the first call and the direct return
		// through a warmed result window see the same owner.
		current := ixgotest.Bind(t, i, "IsCurrent")
		if ixgotest.Invoke(t, i, "IsEntry").Bool() || ixgotest.Call(t, current).Bool() {
			t.Fatal("claimed nil or foreign owner")
		}
		ixgotest.Invoke(t, i, "Mount")
		if !ixgotest.Call(t, current).Bool() {
			t.Fatal("lost context owner")
		}
		indirect, err := i.BindCallback(b["Pair"])
		if err != nil {
			t.Fatal(err)
		}
		if !ixgotest.Invoke(t, i, "Indirect", indirect).Bool() {
			t.Fatal("lost owner through BindCallback")
		}
		if got := ixgotest.Invoke(t, i, "Check").Int(); got != 10 {
			t.Fatalf("same instance: %d", got)
		}
		original := owner.self
		owner.self = nil
		if ixgotest.Invoke(t, i, "IsEntry").Bool() || ixgotest.Call(t, current).Bool() {
			t.Fatal("claimed detached owner")
		}
		owner.self = original
	}
}

func TestNativeMethodResultOwner(t *testing.T) {
	const src = `import "widget"
type Item struct{}
var w widget.Widget
var item Item
func Run() bool {
	w.Attach(&item)
	n,a,b:=w.Pair()
	return n==7 && a==&item && b==a && w.Current()==a
}`
	b := x.Bindings{
		"widget": x.SourcePackage{"widget.go": `package widget
func (w *Widget) Attach(item any) { w.native=New(item) }
func (w *Widget) XgoNative() any {return w.native}`},
		"widget.Widget": x.NativeHandle{Methods: []x.NativeMethodSet{{Prefix: "Get", Names: []string{"Pair", "Current"}}}},
		"widget.New":    x.HostFunc[func(any) any](func(f x.CallFrame) { f.SetAny(0, []any{&mounted{self: f.Any(0)}}) }),
		"widget.GetPair": x.HostFunc[func(any) (int, any, any)](func(f x.CallFrame) {
			owner := f.Any(0).([]any)[0]
			f.SetInt(0, 7)
			f.SetAny(1, owner)
			f.SetAny(2, owner)
		}),
		"widget.GetCurrent": x.HostFunc[func(any) any](func(f x.CallFrame) {
			f.SetAny(0, f.Any(0).([]any)[0])
		}),
	}
	p := ixgotest.Compile(t, src, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		plans := 0
		for _, fn := range prog.ExplainPlan() {
			plans += fn.HostMethods
		}
		if plans != 2 {
			t.Fatal(prog.ExplainPlan())
		}
		f := ixgotest.Func(t, prog, "Run")
		for range 3 {
			if !ixgotest.Call(t, f).Bool() {
				t.Fatal("native method lost its owner")
			}
		}
	}
}
