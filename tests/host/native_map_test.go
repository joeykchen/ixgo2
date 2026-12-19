package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestNativeMapIdentity(t *testing.T) {
	p := ixgotest.Compile(t, `
    import "reflect"
    type Key int
    type Named map[int]int
    type Alias = map[int]int
    func box(m Alias,p *any) any {*p=m;return m}
    func apply(m any) bool {
        a,ok:=m.(map[int]int)
        if !ok || a==nil {return false}
        if _,ok:=m.(Named);ok{return false}
        if _,ok:=m.(map[Key]int);ok{return false}
        if _,ok:=m.(map[int]Key);ok{return false}
        t:=reflect.TypeOf(m)
        if t!=reflect.TypeFor[Alias]() {return false}
        b:=reflect.MakeMap(t).Interface().(map[int]int)
        b[1]=1
        a[0]+=b[1]
        return a[0]==42
    }
    func named(dst map[int]int) bool {
        type M map[int]int
        var v any=M(dst)
        _,ok:=v.(map[int]int)
        return !ok
    }
    `, nil)
	for _, q := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, q)
		box := ixgotest.GoFunc(t, ixgotest.Bind(t, i, "box")).(func(map[int]int, *any) any)
		apply := ixgotest.GoFunc(t, ixgotest.Bind(t, i, "apply")).(func(any) bool)
		var a any
		if got := box(nil, &a); got == nil || got.(map[int]int) != nil || a.(map[int]int) != nil {
			t.Fatal(got, a)
		}
		m := map[int]int{0: 40}
		got := box(m, &a).(map[int]int)
		a.(map[int]int)[0]++
		if !apply(got) || m[0] != 42 {
			t.Fatal("lost map identity", m)
		}
		if !ixgotest.GoFunc(t, ixgotest.Bind(t, i, "named")).(func(map[int]int) bool)(m) {
			t.Fatal("erased named map")
		}
	}
}
