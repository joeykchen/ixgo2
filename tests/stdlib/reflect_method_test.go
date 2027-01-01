package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestReflectBoundMethods(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    type Counter struct{n int}
    func(c Counter) Read()int{return c.n}
    func(c *Counter) Add(xs ...int){for _,x:=range xs{c.n+=x}}
    func(c Counter) hide(){}
    type Outer struct{Counter}
    func run()int{
        o:=Outer{Counter{2}}
        a:=reflect.ValueOf(o)
        p:=reflect.ValueOf(&o)
        if a.NumMethod()!=1||p.NumMethod()!=2||a.MethodByName("Add").IsValid()||p.MethodByName("hide").IsValid(){panic("method set")}
        read:=a.Method(0).Interface().(func()int)
        p.Method(0).CallSlice([]reflect.Value{reflect.ValueOf([]int{2,3})})
        return read()*10+int(p.MethodByName("Read").Call(nil)[0].Int())
    }`, nil)
	if got := ixgotest.Run(t, p, "run").Int(); got != 27 {
		t.Fatal(got)
	}
}

func TestReflectMethodRecover(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    type Target struct{}
    var value int
    func (*Target) Recover(){value=recover().(int)}
    func fail(){defer reflect.ValueOf(new(Target)).Method(0).Interface().(func())();panic(42)}
    func run()int{fail();return value}
    `, nil)
	if got := ixgotest.Run(t, p, "run").Int(); got != 42 {
		t.Fatal(got)
	}
}

func TestReflectAddressableMethod(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    type Counter struct{ N int }
    func(c Counter) Get()int{c.N++;return c.N}
    func run()int{
        x:=Counter{1}
        m:=reflect.ValueOf(&x).Elem().Method(0)
        f:=m.Interface().(func()int)
        x=Counter{3}
        return int(m.Call(nil)[0].Int())*100+f()*10+x.N
    }`, nil)
	if n := ixgotest.Run(t, p, "run").Int(); n != 443 {
		t.Fatalf("got %d, want 443", n)
	}
}

func TestReflectPrivateInterfaceMethod(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
 type i interface{ add(int) int }
 type n int
 func (x n)add(v int)int{return int(x)+v}
 func run()bool{
  var x i=n(3)
  r:=reflect.ValueOf(&x).Elem()
  m:=r.Method(0)
  named:=r.MethodByName("add")
  return m.Kind()==reflect.Func&&m.Type()==named.Type()&&m.Type()==r.Type().Method(0).Type&&
   m.IsValid()&&!m.IsNil()&&!m.CanAddr()&&!m.CanSet()&&m.CanInterface()&&
   reflect.ValueOf(n(3)).MethodByName("add").Kind()==reflect.Invalid&&
   reflect.ValueOf(1).Kind()==reflect.Int&&r.Kind()==reflect.Interface&&x.add(4)==7
 }`, nil)
	for _, q := range []*ixgo2.Program{p, ixgotest.RoundTrip(t, p)} {
		if !ixgotest.Run(t, q, "run").Bool() {
			t.Fatal("invalid interface method")
		}
	}
}

func TestReflectInterfaceMethodIndex(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
	type Reader interface{ Read() int }
	type Counter int
	func (Counter) First() int { return -1 }
	func (c Counter) Read() int { return int(c) }
	func run() bool {
		var r Reader = Counter(42)
		v := reflect.ValueOf(&r).Elem()
		return v.Method(0).Call(nil)[0].Int() == 42 &&
			v.MethodByName("Read").Call(nil)[0].Int() == 42 &&
			!v.MethodByName("First").IsValid()
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestReflectInterfaceMethodOrder(t *testing.T) {
	p := ixgotest.Compile(t, `import ("reflect"; "pkg")
	type Face interface { pkg.Hidden; Écho(); alpha(); zulu() }
	type T struct { pkg.Base }
	func (T) Écho() {}
	func (T) alpha() {}
	func (T) zulu() {}
	func run() bool {
		var x Face = T{}
		v := reflect.ValueOf(&x).Elem()
		t := v.Type()
		for i, name := range []string{"Écho", "alpha", "zulu"} {
			m, ok := t.MethodByName(name)
			if !ok || m.Index != i || t.Method(i).Name != name || !v.MethodByName(name).IsValid() {
				return false
			}
		}
		return t.NumMethod() == 4 && t.Method(2).PkgPath == "main" && t.Method(3).PkgPath == "pkg" &&
			v.MethodByName("zulu").Type().NumIn() == 0 && v.Method(3).Type().NumIn() == 1
	}`, ixgo2.Bindings{"pkg": ixgo2.SourcePackage{"pkg.go": `package pkg
		type Hidden interface { zulu(int) }
		type Base struct{}
		func (Base) zulu(int) {}`}})
	ixgotest.CheckRoundTrip(t, p, true)
}
