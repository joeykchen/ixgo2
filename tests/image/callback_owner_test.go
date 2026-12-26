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
	q, err := (x.LoadOptions{}).LoadBytecode(ixgotest.Marshal(t, p), b)
	if err != nil {
		t.Fatal(err)
	}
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
