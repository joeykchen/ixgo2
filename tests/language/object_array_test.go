package language_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestObjectArrays(t *testing.T) {
	const src = `
    import ("reflect";"io";"errors")
    type ID [3]any
    type Tag int
    func identity()bool{
        var a ID
        if a[0]!=nil || any(a)==any([3]any{}){return false}
        a[0]=Tag(4)
        a[1]=a[0]
        b:=[3]any{Tag(4),Tag(4),nil}
        if a!=b||a==([3]any{4,4,nil}){return false}
        z,ok:=any(b).(ID)
        if ok||z!=(ID{}){return false}
        table:=map[any]int{a:1,b:2}
        alias:=a[:]
        p:=&a[1]
        *p=5
        if alias[1].(int)!=5 || b[1].(Tag)!=4{return false}
        a=ID(b)
        return alias[1].(Tag)==4 && table[a]==1 && table[b]==2
    }
    func compare()(failed bool){
        a:=[2]any{1,[]int{}}
        b:=[2]any{2,[]int{}}
        if a==b{return false}
        defer func(){failed=recover()!=nil}()
        _=a==a
        return
    }
    func descriptors()bool{
        v:=[2]reflect.Type{reflect.TypeOf(Tag(1)),reflect.TypeOf(1)}
        copy:=v
        if any(v)!=any(copy)||v[0]==v[1]{return false}
        p:=(*[2]reflect.Type)(v[:])
        p[1]=p[0]
        if v==copy || v[1]!=v[0]{return false}
        e:=[2]error{io.EOF,errors.New("x")}
        view:=e[:]
        e=[2]error{nil,e[1]}
        return e[0]==nil&&view[0]==nil&&e[1].Error()=="x"
    }
    type Retry func(...Retry) int
    func recursive()bool{
        var a [1]Retry
        a[0]=func(xs ...Retry)int{return len(xs)}
        return a[0](a[0])==1
    }
    func functions()bool{
        n:=0
        var local struct{callbacks [1]func()}
        if local.callbacks[0]!=nil{return false}
        local.callbacks[0]=func(){n++}
        value:=local.callbacks
        view:=local.callbacks[:]
        value[0]()
        clear(view)
        if local.callbacks[0]!=nil||value[0]==nil{return false}
        s:=append(view,value[0],func(){n+=10})
        for _,f:=range s{if f!=nil{f()}}
        var x any=value
        if _,ok:=x.([1]func()int);ok{return false}
        x.([1]func())[0]()
        return n==13
    }
 `
	ixgotest.CheckPredicates(t, ixgotest.Compile(t, src, nil), "identity", "compare", "descriptors", "recursive", "functions")
}

func TestFunctionArrayBudget(t *testing.T) {
	p := ixgotest.Compile(t, `
     var bias int
     func callback()func(){return func(){bias++;pause();bias++}}
     func work(cb func()) int{
         bias=3
         var local struct{callbacks [1]func(); value int}
         local.callbacks[0]=cb
         local.value=4
         if local.callbacks[0]!=nil{local.callbacks[0]()}
         return local.value+bias
     }
 `, x.Bindings{"pause": x.Yield{}})
	i := ixgotest.New(t, p)
	cb := ixgotest.Invoke(t, i, "callback")
	f := ixgotest.Bind(t, i, "work")
	if _, err := f.Call(cb); err != x.ErrYield {
		t.Fatal(err)
	}
	if err := f.Cancel(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Call(cb); err != x.ErrYield {
		t.Fatal(err)
	}
	if got, err := f.Resume(); err != nil || got.Int() != 9 {
		t.Fatalf("%v, %v", got, err)
	}
}

func TestObjectArrayBoundary(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
 var a [2]any
 var b [2]func()
 func input([1]error){}
 func get()[]func(){return b[:]}
 func produce()any{return a}
 `, nil))
	for _, name := range []string{"a", "b"} {
		if _, ok := i.Global(name); ok {
			t.Fatal("exported", name)
		}
	}
	for _, name := range []string{"input", "get"} {
		if _, err := i.Bind(name); err == nil {
			t.Fatal("bound", name)
		}
	}
	if _, err := ixgotest.Bind(t, i, "produce").Call(); err == nil || !strings.Contains(err.Error(), "script-only") {
		t.Fatal("exported boxed array", err)
	}
}
