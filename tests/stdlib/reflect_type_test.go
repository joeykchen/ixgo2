package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestReflectMethodExpressions(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    type Number int
    func (n Number) Add(x int)int{return int(n)+x}
    func (n Number) private() {}
    type Outer struct{Number}
    type Has interface{Add(int)int; private()}
    func run()bool{
        o:=Outer{Number(4)}
        typ:=reflect.TypeOf(o)
        if typ.NumMethod()!=1{return false}
        m,ok:=typ.MethodByName("Add")
        if !ok||m.Index!=0||m.PkgPath!=""||!m.IsExported()||m.Type!=reflect.TypeOf(Outer.Add){return false}
        if m.Func.Interface().(func(Outer,int)int)(o,2)!=6{return false}
        if typ.Method(0).Func.Call([]reflect.Value{reflect.ValueOf(o),reflect.ValueOf(3)})[0].Int()!=7{return false}
        none,ok:=typ.MethodByName("private")
        if ok||none.Func.IsValid()||none.Type!=nil{return false}
        h:=reflect.TypeOf((*Has)(nil)).Elem()
        priv,ok:=h.MethodByName("private")
        return ok&&h.NumMethod()==2&&priv.PkgPath=="main"&&!priv.IsExported()&&!priv.Func.IsValid()
    }`, nil)
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("incorrect method expression")
	}
}

func TestReflectExpressionRecover(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    type Huge [8192]byte
    var value int
    func(Huge)M(){ value=recover().(int) }
    func fail(){
        f:=reflect.TypeOf(Huge{}).Method(0).Func.Interface().(func(Huge))
        defer f(Huge{})
        panic(31)
    }
    func run()int{fail();return value}
    `, nil)
	if got := ixgotest.Run(t, p, "run").Int(); got != 31 {
		t.Fatal(got)
	}
}
