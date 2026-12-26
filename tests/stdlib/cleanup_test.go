package stdlib_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestCleanupLifetime(t *testing.T) {
	p := ixgotest.Compile(t, `
 import "runtime"
 type data struct{ N int }
 var result=make(chan int,3)
 var handle runtime.Cleanup
 func register(){
   x:=7
   d:=data{20}
   off:=runtime.AddCleanup(&x, func(n int){panic("canceled")}, 1)
   off.Stop()
   off.Stop()
   handle=runtime.AddCleanup(&x, func(input data){result<-input.N},d)
   runtime.AddCleanup(&x, func(n int){result<-n+2},d.N)
   d.N=0
 }
 func run()int{
   var zero runtime.Cleanup
   zero.Stop()
   register()
   runtime.GC()
   n:=<-result + <-result
   handle.Stop()
   return n
 }`, nil)
	for _, program := range []bool{false, true} {
		q := p
		if program {
			q = ixgotest.RoundTrip(t, p)
		}
		for _, budget := range []int{1, 17, 100000} {
			checkFinalizerCall(t, ixgotest.Func(t, q, "run"), budget, 42)
		}
	}
}

func TestCleanupConcurrentCallbacks(t *testing.T) {
	p := ixgotest.Compile(t, `
 import "runtime"
 var a=make(chan int)
 var b=make(chan int)
 var out=make(chan int)
 func setup(){
   p:=new(int)
   runtime.AddCleanup(p, func(v int){ a<-v;out<- <-b }, 40)
   runtime.AddCleanup(p, func(v int){ b<-v+<-a }, 2)
 }
 func run()int{setup();runtime.GC();return <-out}
 `, nil)
	checkFinalizerCall(t, ixgotest.Func(t, p, "run"), 1, 42)
}

func TestCleanupGuards(t *testing.T) {
	p := ixgotest.Compile(t, `
 import "runtime"
 func test(n int)(s any){
   defer func(){s=recover()}()
   var p *int
   if n!=0{p=new(int)}
   runtime.AddCleanup(p,func(*int){},p)
   return
 }
 func run()bool{return test(0)=="runtime.AddCleanup: ptr is nil" && test(1)=="runtime.AddCleanup: ptr is equal to arg, cleanup will never run"}
 `, nil)
	ixgotest.CheckScheduled(t, p, true)
}

func TestCleanupFollowsFinalizer(t *testing.T) {
	p := ixgotest.Compile(t, `
 import "runtime"
 type record struct{ N int }
 var retained *record
 var done=make(chan int,2)
 func setup(){
  p:=&record{N:40}
  runtime.AddCleanup(&p.N,func(n int){done<-n},2)
  runtime.SetFinalizer(p,func(v *record){retained=v;done<-v.N})
  runtime.GC()
  runtime.KeepAlive(p)
 }
 func run()int{
  setup()
  runtime.GC()
  n:=<-done
  if n!=40 || retained==nil { panic("cleanup before finalizer") }
  retained=nil
  runtime.GC()
  return n+<-done
 }`, nil)
	checkFinalizerCall(t, ixgotest.Func(t, p, "run"), 10000, 42)
}

func TestCleanupLiveArrayViews(t *testing.T) {
	p := ixgotest.Compile(t, `
	import ("runtime"; "weak")
	type record struct { a [16]int }
	func run() bool {
		var r record
		w := weak.Make(&r)
		h := struct{ p *[16]record }{new([16]record)}
		done := make(chan int, 2)
		cleanup := func(n int) { done <- n }
		runtime.AddCleanup(&r, cleanup, 1)
		runtime.AddCleanup(h.p, cleanup, 2)
		x, y := r.a[:], h.p[0].a[:]
		runtime.GC()
		runtime.GC()
		ok := w.Value() != nil && len(done) == 0
		runtime.KeepAlive(x)
		runtime.KeepAlive(y)
		return ok
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
