package image_test

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImageTypeViews(t *testing.T) {
	p := ixgotest.CompileMethods(t, `type N int16
 type Alias=N
 type Flag=bool
 type Marker struct{}
 type Item struct{ Marker; Count N; V string }
 type AliasItem=Item
 type Box[T any] struct{Value T}
 type Special=Box[uint]
 var V=41
 func Add(n int)int{return n+1}`)
	q := ixgotest.RoundTrip(t, ixgotest.RoundTrip(t, p))
	for _, key := range []string{"N", "Alias", "Flag", "Marker", "Item", "AliasItem", "Special"} {
		v, ok := q.Type("main." + key)
		want, exists := p.Type(key)
		if !ok || !exists || !reflect.DeepEqual(v, want) {
			t.Fatalf("%s: %v want %v", key, v, want)
		}
	}
	item, _ := q.Type("Item")
	alias, _ := q.Type("AliasItem")
	n, _ := q.Type("N")
	f, ok := x.FieldType(item, 1)
	if !ok || f != n || item != alias {
		t.Fatal("lost shared type identities")
	}
	a, b := ixgotest.New(t, q), ixgotest.New(t, q)
	ptr, ok := a.GlobalAddr("V")
	if !ok || *ptr.(*int) != 41 {
		t.Fatal(ptr)
	}
	*ptr.(*int) = 43
	if ptr, ok := b.GlobalAddr("main.V"); !ok || *ptr.(*int) != 41 {
		t.Fatal(ptr)
	}
	if got := ixgotest.Invoke(t, b, "Add", x.Int(41)).Int(); got != 42 {
		t.Fatal(got)
	}
}

func TestImageReceiverIdentity(t *testing.T) {
	p := ixgotest.CompileMethods(t, `
 type Counter struct{ N int }
 type Alias=Counter
 func(c Counter) Read()int{return c.N}
 func(c *Counter) Add(n int)int{c.N+=n;return c.N}
 func New()any{return &Counter{40}}
 func Apply(f func(int)int)int{return f(2)}
 `)
	q := ixgotest.RoundTrip(t, ixgotest.RoundTrip(t, p))
	i := ixgotest.New(t, q)
	v, err := i.Named("*Alias", x.Record(x.Int(40)))
	if err != nil {
		t.Fatal(err)
	}
	for _, obj := range []any{v.Interface(), ixgotest.Invoke(t, i, "New").Interface()} {
		add, err := i.BindMethod(obj, "Add")
		if err != nil {
			t.Fatal(err)
		}
		if n := ixgotest.Invoke(t, i, "Apply", add).Int(); n != 42 {
			t.Fatal(n)
		}
		if field, ok := i.ReceiverField(obj, "N"); !ok || field.Int() != 42 {
			t.Fatal(field, ok)
		}
		read, err := i.BindMethod(obj, "Read")
		if err != nil {
			t.Fatal(err)
		}
		if n := ixgotest.Call(t, read.Func()).Int(); n != 42 {
			t.Fatal(n)
		}
	}
}
