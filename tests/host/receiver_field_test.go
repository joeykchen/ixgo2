package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReceiverField(t *testing.T) {
	p := ixgotest.CompileMethods(t, `
    type Count int16
    type T struct{ N Count; Flag bool; Text string; secret int }
    type Alias=T
    func(v T) Value()int{return int(v.N)}
    func(v *T) Add(n int){v.N+=Count(n)}
    func create()any{return &T{N:41}}
    func missing()any{return (*T)(nil)}
    type Opaque struct{ N int }
    func store()[]any{return []any{Opaque{N:41}}}
    type Scalar int
    func(Scalar) Method(){}
    func other()any{return Scalar(3)}
    `)
	i, j := ixgotest.New(t, p), ixgotest.New(t, p)
	read := func(obj any, field string) x.Value {
		t.Helper()
		v, ok := i.ReceiverField(obj, field)
		if !ok {
			t.Fatalf("missing %s", field)
		}
		return v
	}
	for _, name := range []string{"T", "*Alias"} {
		recv, e := i.Named(name, x.Record(x.Int16(40), x.Bool(true), x.String("ok"), x.Int(3)))
		if e != nil {
			t.Fatal(e)
		}
		obj := recv.Interface()
		before := read(obj, "N")
		if before.Interface() != int16(40) || !read(obj, "Flag").Bool() || read(obj, "Text").Text() != "ok" {
			t.Fatal("unexpected fields")
		}
		if name == "*Alias" {
			f, e := i.BindMethod(obj, "Add")
			if e != nil {
				t.Fatal(e)
			}
			ixgotest.Call(t, f.Func(), x.Int(2))
			if read(obj, "N").Int16() != 42 || before.Int16() != 40 {
				t.Fatal("stale or aliased snapshot")
			}
		}
		for _, field := range []string{"secret", "Missing", ""} {
			if _, ok := i.ReceiverField(obj, field); ok {
				t.Fatal("exposed", field)
			}
		}
		if _, ok := j.ReceiverField(obj, "N"); ok {
			t.Fatal("accepted foreign receiver")
		}
	}
	get := func(name string) any { return ixgotest.Invoke(t, i, name).Interface() }
	if read(get("create"), "N").Int16() != 41 {
		t.Fatal("script result")
	}
	for _, bad := range []any{nil, struct{ N int }{}, get("other"), get("missing"), ixgotest.Invoke(t, i, "store").Anys()[0]} {
		if _, ok := i.ReceiverField(bad, "N"); ok {
			t.Fatal("accepted invalid receiver")
		}
	}
}
