package stdlib_test

import (
	"go/constant"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestLibraryIntegerKinds(t *testing.T) {
	p := ixgotest.Compile(t, `import ("reflect";"go/constant")
 type Word int16
 type S struct { N int }
 type Vector []S
 func Check()bool{
 v:=constant.MakeInt64(-42)
 n,ok:=constant.Int64Val(v)
 var a any=v
 w,isValue:=a.(constant.Value)
 if !ok || n!=-42 || !isValue || w.Kind()!=constant.Int || v.String()!="-42" || v.ExactString()!="-42" {return false}
 var r any=reflect.TypeOf(42)
 var k reflect.Kind=reflect.Int
 if r.(interface{String()string}).String()!="int" || a.(interface{String()string}).String()!="-42" { return false }
 return reflect.TypeOf(42).Kind()==k && reflect.TypeOf(Word(1)).Kind()==reflect.Int16 &&
 reflect.TypeOf(S{}).Kind()==reflect.Struct && reflect.TypeOf(new(S)).Kind()==reflect.Ptr &&
 reflect.TypeOf(Vector{}).Kind()==reflect.Slice && reflect.TypeOf([]S{}).Kind()==reflect.Slice &&
 reflect.TypeOf(map[int]string{}).Kind()==reflect.Map && reflect.TypeOf(Check).Kind()==reflect.Func
 }`, nil)
	if !ixgotest.Run(t, p, "Check").Bool() {
		t.Fatal("bad kind")
	}
}
func TestSourceFunctionAdapters(t *testing.T) {
	const lib = "test/a/v2"
	calls := 0
	hosts := x.Bindings{lib: x.SourcePackage{"pkg.go": `package a
 import("reflect";"go/constant")
 func F(t reflect.Type, n constant.Value)int{return 0}
 func Add(a,b int)int{return -1}`},
		lib + ".F": x.DirectFunc(func(c x.FunctionCall) x.Value {
			calls++
			if c.Arg(0).Interface() != reflect.TypeFor[int]() {
				t.Errorf("wrong type")
			}
			n, ok := constant.Int64Val(c.Arg(1).Interface().(constant.Value))
			if !ok {
				t.Error("not an integer")
			}
			return x.Int(int(n))
		}),
		lib + ".Add": func(a, b int) int { return a + b },
	}
	p := ixgotest.Compile(t, `import("test/a/v2";"go/constant";"reflect")
 func Run() int {f:=a.F;return a.Add(f(reflect.TypeOf(2),constant.MakeInt64(40)),2)}`, hosts)
	if n := ixgotest.Run(t, p, "Run").Int(); n != 42 || calls != 1 {
		t.Fatal(n, calls)
	}
	if len(hosts) != 3 {
		t.Fatal("modified bindings")
	}
}
func TestSourceFunctionAdapterGuards(t *testing.T) {
	if _, err := compiler.Compile("main.go", `package main;import("reflect";"go/constant");var _ =reflect.Int==constant.Int`, nil); err == nil {
		t.Fatal("mixed Kind types")
	}
	if _, err := compiler.Compile("main.go", `package main;import _ "p"`, x.Bindings{"p": x.SourcePackage{"p.go": "package p;func hidden()int{return 1}"}, "p.hidden": func() int { return 2 }}); err == nil {
		t.Fatal("overrode an imported private function")
	}
	for _, decl := range []string{
		"func F(x interface{M()})int{return 1}",
		"func F()reflect.Type{return nil}",
		"func F(x *reflect.Type)int{return 1}",
	} {
		_, err := compiler.Compile("main.go", `package main;import _ "p"`, x.Bindings{
			"p":   x.SourcePackage{"p.go": `package p;import "reflect";var _ reflect.Type;` + decl},
			"p.F": x.DirectFunc(func(x.FunctionCall) x.Value { return x.Int(1) }),
		})
		if err == nil {
			t.Fatal("accepted", decl)
		}
	}
}
