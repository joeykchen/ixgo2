package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReflectCollections(t *testing.T) {
	for name, src := range map[string]string{
		"slice": `func run() string {
    v:=reflect.MakeSlice(reflect.TypeOf([]int{}),1,3)
    reflect.Copy(v,reflect.ValueOf([]int{10}))
    v=reflect.Append(v,reflect.ValueOf(12))
    v=reflect.AppendSlice(v,reflect.ValueOf([]int{20}))
    a:=v.Interface().([]int)
    if v.Cap()==3 && a[0]+a[1]+a[2]==42 {return "ok"};return "wrong"
   }`,
		"array": `func run() string {
    var a [1]int
    reflect.Copy(reflect.ValueOf(&a).Elem(),reflect.ValueOf([]int{42}))
    if a[0]==42{return "ok"};return "wrong"
   }`,
		"map": `func run()string{
     m:=map[string]int{"k":41}
     v,k:=reflect.ValueOf(m),reflect.ValueOf("k")
     a:=reflect.MakeMapWithSize(v.Type(),1)
     a.SetMapIndex(k,v.MapIndex(k))
     v.SetMapIndex(k,reflect.ValueOf(42))
     var empty reflect.Value
     v.SetMapIndex(k,empty)
     if len(m)==0 && !v.MapIndex(k).IsValid() && a.Interface().(map[string]int)["k"]==41 && reflect.MakeMap(v.Type()).Len()==0{return "ok"};return "wrong"
   }`,
		"record": `type Point struct{ X int };type Pair struct{ *Point }
   func run()string{
    p:=Pair{&Point{1}}
    v:=reflect.ValueOf(&p).Elem()
    v.FieldByName("X").SetInt(42)
    if !v.FieldByName("Y").IsValid() && v.FieldByIndex([]int{0,0}).Int()==42 && p.X==42{return "ok"};return "wrong"
   }`,
		"equal": `type A struct{ S []int };type B struct{ S []int }
   func run()string{
    if reflect.DeepEqual(A{[]int{1}},A{[]int{1}}) && !reflect.DeepEqual(A{},B{}) && !reflect.DeepEqual([]int{},[]int(nil)){return "ok"};return "wrong"
   }`,
	} {
		t.Run(name, func(t *testing.T) { ixgotest.CheckBoundString(t, "import \"reflect\"\n"+src, nil, "ok") })
	}
}

func TestReflectClear(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	type item struct{ n int }
	func run() bool {
		m := map[string]item{"a":{1}}
		var empty map[string]item
		reflect.ValueOf(empty).Clear()
		reflect.ValueOf(m).Clear()
		a := []item{{1},{2}}
		ptr := &a[0].n
		reflect.ValueOf(a[:1]).Clear()
		b := []int{1,2}
		reflect.ValueOf(b).Clear()
		return len(m)==0 && *ptr==0 && a[1].n==2 && b[0]==0 && b[1]==0
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestReflectClearPrivate(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	func denied(v reflect.Value) (ok bool) {
		defer func(){ ok = recover() != nil }()
		v.Clear()
		return false
	}
	func run(x any) bool {
		v := reflect.ValueOf(x)
		return denied(v.Field(0)) && denied(v.Field(1))
	}`, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		v := struct {
			a []int
			m map[int]int
		}{[]int{1}, map[int]int{2: 3}}
		if !ixgotest.Run(t, program, "run", x.Any(v)).Bool() || v.a[0] != 1 || v.m[2] != 3 {
			t.Fatal("cleared unexported host data")
		}
	}
}
