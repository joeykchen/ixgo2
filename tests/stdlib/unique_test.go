package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestUnique(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"nan", `func run()bool{z:=0.;n:=z/z;a,b:=unique.Make(n),unique.Make(n);return a==a&&a!=b&&a.Value()!=a.Value()}`},
		{"signed-zero", `func run()bool{z:=0.;a,b:=unique.Make(-z),unique.Make(z);return a==b&&1/a.Value()==1/b.Value()}`},
		{"array", `func run()bool{x:=[2]int{1,2};h:=unique.Make(x);x[1]=3;return h.Value()[1]==2&&h!=unique.Make(x)}`},
		{"key-alias", `type A int
 func run()bool{a,b:=unique.Make[any](A(1)),unique.Make[any](1);return a!=b&&a.Value().(A)==1&&b.Value().(int)==1}`},
		{"nested", `func run()bool{ x:=unique.Make(41); z:=unique.Make(x);return z.Value()==x&&z==unique.Make(x)}`},
		{"typed-nil", `func run()bool{var p *int; x:=unique.Make(p);return x.Value()==nil&&x==unique.Make((*int)(nil))}`},
		{"zero-panic", `func bad()(msg string){defer func(){if x:=recover();x!=nil{msg=x.(error).Error()}}();var h unique.Handle[int];_=h.Value();return}
 func run()bool{return bad()=="runtime error: invalid memory address or nil pointer dereference"}`},
		{"unhashable", `func bad()(msg string){defer func(){if x:=recover();x!=nil{msg=x.(error).Error()}}();_=unique.Make[any]([]int{1});return}
 func run()bool{return bad()=="runtime error: hash of unhashable type []int"}`},
		{"concurrent", `func run()bool{
  c:=make(chan unique.Handle[int],2)
  go func(){c<-unique.Make(42)}()
  go func(){c<-unique.Make(42)}()
  a,b:=<-c,<-c;return a==b&&a.Value()==42}`},
		{"sweep", `func run()bool{
   x:=unique.Make(0)
   for i:=1;i<=200;i++ {if unique.Make(i).Value()!=i{return false}}
   return x==unique.Make(0)}`},
		{"basic", `func run()bool{a,b:=unique.Make("x"),unique.Make("x");return a==b&&a.Value()=="x"&&a!=unique.Make("y")}`},
		{"zero", `func run()bool{var h unique.Handle[int];a:=unique.Make(0);return h!=a&&a.Value()==0&&h==unique.Handle[int]{}}`},
		{"struct", `type T struct{A int;B string}
 func run()bool{r:=T{2,"a"}; h:=unique.Make(r); z:=h.Value(); z.A=0;return h==unique.Make(r)&&h.Value()==r&&h!=unique.Make(z)}`},
		{"nil", `func run()bool{ h:=unique.Make[any](nil);return h==unique.Make[any](nil)&&h.Value()==nil }`},
		{"pointer", `func run()bool{x:=42;y:=42; h:=unique.Make(&x);x=7;return h==unique.Make(&x)&&h!=unique.Make(&y)&&*h.Value()==7}`},
		{"mixed", `func run()bool{ i:=unique.Make(42); a:=unique.Make[any](42); return i.Value()==a.Value()&&any(i)!=any(a) }`},
		{"generic", `func makeKey[T comparable](x T)func()unique.Handle[T]{return func()unique.Handle[T]{return unique.Make(x)}}
 func run()bool{f:=makeKey(42);h:=f();m:=map[unique.Handle[int]]int{h:42};return m[f()]==42&&f().Value()==42}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, `import "unique";`+tc.body, nil)
			ixgotest.CheckRoundTrip(t, p, true)
		})
	}
}

// A live handle must protect its key. The per-instance index may outlive
// both, even when the script never interns anything else.
func TestUniqueLifetime(t *testing.T) {
	p := ixgotest.Compile(t, `
 import("runtime";"unique")
 var live unique.Handle[*int]
 var released=make(chan int,1)
 func setup(){
  v:=new(int);*v=42
  runtime.SetFinalizer(v,func(p *int){released<-*p})
  live=unique.Make(v)
 }
 func drop(){
  runtime.GC()
  if live!=unique.Make(live.Value()){panic("lost live handle")}
  live=unique.Handle[*int]{}
 }
 func collect()int{runtime.GC();return <-released}`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		inst := ixgotest.New(t, prog)
		ixgotest.Invoke(t, inst, "setup")
		ixgotest.Invoke(t, inst, "drop")
		checkFinalizerCall(t, ixgotest.Bind(t, inst, "collect"), 1, 42)
	}
}

func TestUniqueRejected(t *testing.T) {
	for _, expr := range []string{`unique.Make([]int{1})`, `unique.Make(42).p`, `unique.Handle[int](unique.Make[int32](42))`} {
		if _, err := compiler.Compile("main.go", `package main;import "unique";var _=`+expr, nil); err == nil {
			t.Errorf("accepted %s", expr)
		}
	}
}
