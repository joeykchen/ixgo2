package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReflectionAcrossPackages(t *testing.T) {
	p := ixgotest.Compile(t, `import "lib"
 type Counter int
 func(c Counter) Read()int{return int(c)}
 func run()int{return lib.Read(Counter(7))}
 `, x.Bindings{"lib": x.SourcePackage{"read.go": `package lib
 import "reflect"
 func Read(x any)int{
    m:=reflect.ValueOf(x).MethodByName("Read")
    return int(m.Call(nil)[0].Int())
 }`}})
	if got := ixgotest.Run(t, p, "run").Int(); got != 7 {
		t.Fatal(got)
	}
}

func TestReflectDynamicQuery(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
 func run()int{
    v:=reflect.ValueOf(struct{N int}{3})
    get:=reflect.ValueOf(v).MethodByName("Field").Interface().(func(int)reflect.Value)
    return int(get(0).Int())
 }`, nil)
	if got := ixgotest.Run(t, p, "run").Int(); got != 3 {
		t.Fatal(got)
	}
}
