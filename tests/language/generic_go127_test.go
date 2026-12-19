//go:build go1.27

package language_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestConcreteMethods(t *testing.T) {
	for _, tc := range []struct{ name, src string }{
		{"promoted", `import "reflect"
			type Box[T any] struct{ V T }
			type Outer struct{ Box[int] }
			func (b Box[T]) Get() T { return b.V }
			func (b Box[T]) Pair[A,B any](a A,c B)(T,A,B){ return b.V,a,c }
			func (b *Box[T]) Put[U any](v T,u U)U { b.V=v; return u }
			func (Box[T]) Label[U any]()string{
				type mark struct{X T; Y U}
				return reflect.TypeOf(mark{}).String()
			}
			func run()bool{
				o:=Outer{Box[int]{42}}
				val:=o.Pair[string,bool]
				var ptr func(int,bool)bool=o.Put
				expr:=Outer.Pair[string,bool]
				var pexpr func(*Outer,int,string)string=(*Outer).Put
				if !ptr(7,true){return false}
				if v,a,b:=val("x",true);v!=42||a!="x"||!b{return false}
				if v,a,b:=expr(o,"y",false);v!=7||a!="y"||b{return false}
				if pexpr(&o,8,"z")!="z"||o.V!=8{return false}
				if v,a,b:=o.Pair[int](1,"q");v!=8||a!=1||b!="q"{return false}
				if v,a,b:=(*Outer).Pair(&o,1,true);v!=8||a!=1||!b{return false}
				if v,a,b:=(Box[string]{"x"}).Pair[int,bool](3,false);v!="x"||a!=3||b{return false}
				var i interface{ Get()int }=o
				return i.Get()==8&&reflect.TypeOf(o).NumMethod()==1&&
					o.Label[bool]()=="main.mark[int,bool]"&&o.Label[int]()=="main.mark[int,int]"
			}`},
		{"lifecycle", `type N int
			func(n *N) Add[T ~int](v T){ *n+=N(v) }
			func(n N) Echo[T any](v T)T{
				if n==0{return v}
				return (n-1).Echo(v)
			}
			func(n N) Send[T any](q chan T,v T){q<-v}
			func(n N) Each[T any](yield func(T)bool){var z T;yield(z)}
			func run()(ok bool){
				var n N=3
				q:=make(chan string)
				defer func(){ok=ok&&n==8}()
				defer n.Add[int](5)
				go n.Send(q,"ok")
				var id func(int)int=n.Echo
				total:=id(1)
				for v:=range n.Each[int]{total+=1+v}
				return total==2&&n.Echo(<-q)=="ok"
			}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, tc.src, nil)
			for _, budget := range []int{x.DefaultBudget, 1} {
				f := ixgotest.Func(t, p, "run")
				f.Budget = budget
				v, err := f.Call()
				for step := 0; step < 1000 && err == x.ErrBudget; step++ {
					v, err = f.Resume()
				}
				if err != nil || !v.Bool() {
					t.Fatalf("budget %d: %v, %v", budget, v.Interface(), err)
				}
			}
		})
	}
}

func TestConcreteMethodConstraints(t *testing.T) {
	if _, err := compiler.Compile("bad.go", `package main
			type S int
			func(S) F[T ~int](n T){}
			func run(){S(1).F("bad")}`, nil); err == nil {
		t.Fatal("constraint was ignored")
	}
	if _, err := compiler.Compile("host.go", `package main; import "test/p";func run(){p.N(0).F[int]()}`, x.Bindings{
		"test/p":     x.SourcePackage{"p.go": `package p; type N int; func (N) F[T any](){}`},
		"test/p.N.F": x.DirectMethod(func(x.MethodCall) x.Value { return x.Value{} }),
	}); err == nil || !strings.Contains(err.Error(), "unsupported direct method signature") {
		t.Fatalf("generic direct binding: %v", err)
	}
}

func TestGenericPrintMethods(t *testing.T) {
	p := ixgotest.Compile(t, `import "fmt"
    type number int
    func(number) String[T any]() string{return "not called"}
    type Box struct{ N number }
    func(Box) Format[T any]() {}
    func(*Box) Error[T any]() string{return "not called"}
    func run() string {
        b:=Box{7}
        return fmt.Sprint(b,"/",&b)
    }`, nil)
	if got := ixgotest.Run(t, p, "run").Text(); got != "{7}/&{7}" {
		t.Fatal(got)
	}
}
