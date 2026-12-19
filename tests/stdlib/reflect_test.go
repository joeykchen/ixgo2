package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestReflectQueries(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	type Item struct{ X int }
	type Other Item
	func run() bool {
		var empty any
		if reflect.TypeOf(empty)!=nil || reflect.TypeOf(nil)!=nil {return false}
		var t reflect.Type = reflect.TypeOf(byte(0))
		f:=t.String
		s:=reflect.SliceOf(t)
		var a any=s
		z,ok:=a.(reflect.Type)
		if !ok || z!=s || f()!="uint8" || s.String()!="[]uint8" || s.Comparable() || s.Elem()!=t {return false}
		x:=reflect.TypeOf(Item{})
		var b any=Item{1}
		if x.Name()!="Item" || x.PkgPath()!="main" || x.String()!="main.Item" || !x.Comparable() {return false}
		if x!=reflect.TypeOf(b) || x==reflect.TypeOf(Other{}) {return false}
		var ptr *Item
		pt:=reflect.TypeOf(ptr)
		if pt==nil || pt.Elem()!=x || pt!=reflect.PointerTo(x) || !pt.Comparable(){return false}
		_,bad:=b.(reflect.Type)
		return !bad && reflect.SliceOf(x)==reflect.SliceOf(x) && reflect.SliceOf(x).Elem()==x
	}`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("reflect.Type identity or query failed")
	}
}

func TestReflectLocalTypeArguments(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	func local[T any]() string {
		type Named int
		type Pair[A, B any] struct{}
		return reflect.TypeOf(Pair[Named, T]{}).String()
	}
	func run()string{return local[int]()+"/"+local[string]()}`, nil)
	got := ixgotest.Run(t, p, "run").Text()
	want := "main.Pair[int;main.Named[int]·1,int]/main.Pair[string;main.Named[string]·1,string]"
	if got != want {
		t.Fatalf("type names %q, want %q", got, want)
	}
}

func TestAnonymousRecordNames(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
 type Entry struct{N int}
 func names()[]string{
 return []string{
  reflect.TypeOf(struct{Entry}{}).String(),
  reflect.TypeOf(struct{*Entry; B bool}{}).String(),
  reflect.TypeOf(struct{A int;B string}{}).String(),
  reflect.TypeOf(struct{int}{}).String(),
 }
 }`, nil)
	got := ixgotest.Run(t, p, "names").Interface().([]string)
	for i, want := range []string{"struct { Entry main.Entry }", "struct { Entry *main.Entry; B bool }", "struct { A int; B string }", "struct { int int }"} {
		if got[i] != want {
			t.Errorf("got %q, want %q", got[i], want)
		}
	}
}
