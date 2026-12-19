package upstream

import (
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayHostTypeOf(t *testing.T) {
	src := symbolSource(t, "context_test.go", privateTest)
	ref := loadReference(t, src)
	typ, ok := ref.GetType("hidden")
	if !ok {
		t.Fatal("missing hidden")
	}
	recv := reflect.New(typ).Elem()
	recv.SetInt(40)
	want := int(recv.MethodByName("Add").Call([]reflect.Value{reflect.ValueOf(2)})[0].Int())
	if want != 42 {
		t.Fatal(want)
	}
	const probe = `package main
 import "reflect"
 func Check()int{
  var query func(any)reflect.Type = typeof
  v:=hidden(40)
  t:=query(v)
  if t!=reflect.TypeOf(v)||t.Name()!="hidden"||t.PkgPath()!="main"||t.Kind()!=reflect.Int||t.NumMethod()!=1{panic("identity")}
  m,ok:=t.MethodByName("Add")
  if !ok||t.Method(m.Index).Name!="Add"{panic("method")}
  return int(m.Func.Call([]reflect.Value{reflect.ValueOf(v),reflect.ValueOf(2)})[0].Int())
 }`
	checkTypeProbe(t, map[string]string{"private.go": src, "check.go": probe}, ixgo2.Bindings{"typeof": reflect.TypeOf}, want)
}

func TestReplayHostModeIdentity(t *testing.T) {
	typ := reflect.TypeOf(ixgo.Mode(0))
	if typ.Name() != "Mode" || typ.PkgPath() != "github.com/goplus/ixgo" {
		t.Fatal(typ)
	}
	const src = `package main
 func Check()(string,string,int){
 t:=mode()
 return t.PkgPath(),t.Name(),int(t.Kind())
 }`
	checkTypeProbe(t, map[string]string{"mode.go": src}, ixgo2.Bindings{"mode": func() reflect.Type { return typ }}, []any{typ.PkgPath(), typ.Name(), int(typ.Kind())})
}

func TestReplayHostArrayType(t *testing.T) {
	src := symbolSource(t, "interp_test.go", "TestReflectArray")
	ref := loadReference(t, src)
	typ, ok := ref.GetType("IntArray")
	if !ok {
		t.Fatal("missing IntArray")
	}
	v := reflect.New(typ).Elem()
	v.Addr().MethodByName("Set").Call([]reflect.Value{reflect.ValueOf(100), reflect.ValueOf(200)})
	out := v.MethodByName("Scale").Call([]reflect.Value{reflect.ValueOf(5)})[0]
	want := []any{typ.PkgPath(), typ.Name(), int(typ.Kind()), out.Index(0).Int(), out.Index(1).Int()}
	if want[3] != int64(500) || want[4] != int64(1000) {
		t.Fatal(want)
	}
	const probe = `package main
 import "reflect"
 func Check()(string,string,int,int64,int64){
  var a IntArray
  t:=typeof(a)
  if t!=reflect.TypeOf(a)||t!=typeof(&a).Elem(){panic("identity")}
  set,ok:=typeof(&a).MethodByName("Set")
  if !ok{panic("missing Set")}
  set.Func.Call([]reflect.Value{reflect.ValueOf(&a),reflect.ValueOf(100),reflect.ValueOf(200)})
  scale,ok:=t.MethodByName("Scale")
  if !ok{panic("missing Scale")}
  out:=t.Method(scale.Index).Func.Call([]reflect.Value{reflect.ValueOf(a),reflect.ValueOf(5)})[0]
  return t.PkgPath(),t.Name(),int(t.Kind()),out.Index(0).Int(),out.Index(1).Int()
 }`
	checkTypeProbe(t, map[string]string{"array.go": src, "check.go": probe}, ixgo2.Bindings{"typeof": reflect.TypeOf}, want)
}

func checkTypeProbe(t *testing.T, files map[string]string, hosts ixgo2.Bindings, want any) {
	t.Helper()
	p, err := compiler.CompileFiles(files, hosts)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		got, e := instructionCall(t, i, budget, "Check")
		if e != nil || !reflect.DeepEqual(got.Interface(), want) {
			t.Fatalf("budget %d: got %#v, %v; want %#v", budget, got.Interface(), e, want)
		}
	}
}
