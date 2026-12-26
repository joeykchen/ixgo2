package stdlib_test

import (
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestMakeFuncRecover(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    var got int
    func check(args []reflect.Value)[]reflect.Value {
        if args==nil||len(args)!=0{panic("empty arguments")}; got=recover().(int)
        return nil
    }
    func fail(){
        f:=reflect.MakeFunc(reflect.TypeOf((func())(nil)),check).Interface().(func())
        defer f()
        panic(15)
    }
    func nested(args []reflect.Value)[]reflect.Value{
        args[0].Interface().(func())()
        return nil
    }
    func inner(args []reflect.Value)[]reflect.Value{
        if recover()!=nil{panic("spurious recover")}
        return nil
    }
    func deeper(){
        defer func(){got+=recover().(int)}()
        f:=reflect.MakeFunc(reflect.TypeOf((func(func()))(nil)),nested).Interface().(func(func()))
        g:=reflect.MakeFunc(reflect.TypeOf((func())(nil)),inner).Interface().(func())
        defer f(g)
        panic(16)
    }
    func run()int{fail();deeper();return got}
    `, nil)
	if got := ixgotest.Run(t, p, "run").Int(); got != 31 {
		t.Fatal(got)
	}
}

func TestMakeFuncCall(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    type Add func(int,...int)(int,string)
    func run()int{
        count:=0
        f:=reflect.MakeFunc(reflect.TypeOf(Add(nil)),func(args []reflect.Value)[]reflect.Value{
            count++
            n:=args[0].Interface().(int)
            for _,v:=range args[1].Interface().([]int){n+=v}
            return []reflect.Value{reflect.ValueOf(n),reflect.ValueOf("ok")}
        })
        a,s:=f.Interface().(Add)(1,2,3)
        if s!="ok" {panic("result")}
        b:=f.Call([]reflect.Value{reflect.ValueOf(6),reflect.ValueOf(7)})
        return a+int(b[0].Int())+count
    }`, nil)
	f := ixgotest.Func(t, p, "run")
	f.Budget = 1
	v, err := f.Call()
	for i := 0; errors.Is(err, x.ErrBudget) && i < 1000; i++ {
		v, err = f.Resume()
	}
	if err != nil || v.Int() != 21 {
		t.Fatalf("got %v, %v", v, err)
	}
}

func TestMakeFuncChecks(t *testing.T) {
	p := ixgotest.Compile(t, `import "reflect"
    func invalid(results []reflect.Value)(ok bool){
        defer func(){ok=recover()!=nil}()
        f:=reflect.MakeFunc(reflect.TypeOf((func()int)(nil)),func([]reflect.Value)[]reflect.Value{return results})
        f.Interface().(func()int)()
        return false
    }
    func run()bool{
        var result [1]reflect.Value
        if !invalid(nil) || !invalid(result[:]) { return false }
        result[0] = reflect.ValueOf("wrong")
        if !invalid(result[:]) { return false }
        result[0] = reflect.ValueOf(3)
        return !invalid(result[:])
    }`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
