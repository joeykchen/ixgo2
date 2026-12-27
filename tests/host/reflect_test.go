package host_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestHostTypeOf(t *testing.T) {
	for _, src := range []string{
		`import "reflect"
 type Named int
 func run()bool{
 var f func(any)reflect.Type = typeof
 v := Named(42)
 t := f(v)
 return t==reflect.TypeOf(v)&&t!=typeof(42)&&t.Kind()==reflect.Int&&t.Name()=="Named"&&t.PkgPath()=="main"&&typeof(nil)==nil
 }`,
		`type Count int
 func (Count) Read()int{return 42}
 func run()bool{return typeof(Count(0)).NumMethod()==1}`,
		`type Item struct{N int}
 func run()bool{
 x:=Item{}
 t:=typeof(x)
 return t.Name()=="Item"&&t.PkgPath()=="main"&&t.NumField()==1&&t.Field(0).Name=="N"&&t.Field(0).Type==typeof(42)
 }`,
	} {
		p := ixgotest.Compile(t, src, x.Bindings{"typeof": reflect.TypeOf})
		if !ixgotest.Run(t, p, "run").Bool() {
			t.Fatal(src)
		}
	}
}

func TestHostReflectType(t *testing.T) {
	const src = `import "reflect"
 func run(methods bool)bool{
 t:=native()
 if t!=custom(42)||t.Name()!="Duration"||t.PkgPath()!="time"||t.Kind()!=reflect.Int64{return false}
 if !methods{
  _,ok:=t.MethodByName("String")
  return t.NumMethod()==0&&!ok
 }
 if t.NumMethod()==0{return false}
 m,ok:=t.MethodByName("String")
 if !ok||m.Name!="String"||!m.IsExported()||!m.Func.IsValid()||m.Type!=m.Func.Type(){return false}
 byIndex:=t.Method(m.Index)
 _,bad:=t.MethodByName("missing")
 return byIndex.Name==m.Name&&byIndex.Type==m.Type&&!bad
 }`
	calls := 0
	p := ixgotest.Compile(t, src, x.Bindings{
		"native": func() reflect.Type { return reflect.TypeFor[time.Duration]() },
		"custom": func(v any) reflect.Type {
			calls++
			if v != 42 {
				t.Fatal(v)
			}
			return reflect.TypeFor[time.Duration]()
		},
	})
	if !ixgotest.Run(t, p, "run", x.Bool(nativeMethods)).Bool() || calls != 1 {
		t.Fatal(calls)
	}
}
