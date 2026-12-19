package language_test

import (
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestEmptyStructSlice(t *testing.T) {
	const src = `
 type E = struct{}
 func spread(items ...E) []E { return items }
 func ordinary() bool {
     var zs []E
     if zs!=nil || make([]E,0)==nil || spread()!=nil || len([]E{1<<30:{}})!=1<<30+1 { return false }
     a:=[3]E{}
     b:=a[:]
     b[0]=E{}
     p:=&a[1]
     *p=E{}
     a[2]=*p
     if *p!=b[1] || p!=&b[1] || [3]E(b) != a || *(*[2]E)(b) != [2]E{} {return false}
     clear(b)
     return copy(b,spread(E{},E{}))==2 && len(append(b,b...))==6
 }
 func boxed() bool {
     type Named struct{}
     var v any=[]E{{}}
     _,ok:=v.([]Named)
     return !ok && len(v.([]E))==1
 }
 func huge() bool {
     n:=int(^uint(0)>>1)
     values:=make([]E,n-1,n)
     values=append(values,E{})
     values[n-1]=E{}
     tail:=values[n-1:n:n]
     return len(values)==n && cap(values)==n && copy(tail,values)==1 && len(append(values[:n-2],E{},E{}))==n
 }
 func bound() (failed bool) {
    defer func(){failed=recover()!=nil}()
    _=make([]struct{N int},1<<30)
    return
 }
 `
	ixgotest.CheckPredicates(t, ixgotest.Compile(t, src, nil), "ordinary", "boxed", "huge", "bound")
}

func TestEmptyStructSliceBoundary(t *testing.T) {
	p := ixgotest.Compile(t, `
    func one(a []struct{}) []struct{} {return append(a,struct{}{})}
    func two(a []struct{}) []struct{} {return append(a,struct{}{},struct{}{})}
    func spread(a []struct{}) []struct{} {return append(a,a...)}
    func fromAny(a any) []struct{} {return a.([]struct{})}
 `, nil)
	i := ixgotest.New(t, p)
	items := make([]struct{}, math.MaxInt)
	for _, name := range []string{"one", "two", "spread"} {
		f := ixgotest.Bind(t, i, name)
		_, err := f.Call(x.EmptyStructs(items))
		var e *x.PanicError
		if !errors.As(err, &e) || fmt.Sprint(e.Value) != "runtime error: len out of range" {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if got := ixgotest.Invoke(t, i, "one", x.EmptyStructs(items[:math.MaxInt-1])).Interface().([]struct{}); len(got) != math.MaxInt {
		t.Fatalf("got length %d", len(got))
	}
	got := ixgotest.Invoke(t, i, "fromAny", x.Any(items))
	if got.Type() != "[]struct{}" || len(got.Interface().([]struct{})) != math.MaxInt {
		t.Fatal("type/length mismatch")
	}
}
