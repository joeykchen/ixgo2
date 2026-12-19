package stdlib_test

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// A slice or element pointer refers to separate backing storage. The
// finalizer must not mutate that storage under a still-live view.
func TestFinalizerFieldViews(t *testing.T) {
	for _, tc := range []struct{ name, view, read string }{
		{"slice", "a:=(*pp).A[:]", "a[0]"},
		{"element", "a:=&(*pp).A[0]", "*a"},
		{"array", "a:=&(*pp).A", "a[0]"},
		{"nested slice", "a:=(*pp).B.A[:]", "a[0]"},
		{"nested array", "a:=&(*pp).B.A", "a[0]"},
		{"returned", "a:=view(*pp); p=nil", "a[0]"},
		{"two fields", "a,b:=(*pp).A[:],&(*pp).B.A[0]; p=nil", "(a[0]+*b)/2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ixgotest.Compile(t, fmt.Sprintf(`import "runtime"
            type inner struct{ A [32]byte }
            type item struct{ A [32]byte; B inner }
            func view(p *item) []byte {return p.A[:]}
            func run() int {
                p:=new(item)
                p.A[0],p.B.A[0]=42,42
                runtime.SetFinalizer(p,func(q *item){q.A[0],q.B.A[0]=7,7})
                pp:=&p
                %s
                for j:=0;j<4;j++ {runtime.GC()}
                return int(%s)
            }`, tc.view, tc.read), nil)
			ixgotest.CheckScheduled(t, p, 42)
		})
	}
}

// Views made before registration survive task exit, suspension and a GC.
// Neither return nor cancellation can leave the call holding the record.
func TestFinalizerViewRelease(t *testing.T) {
	p := ixgotest.Compile(t, `import "runtime"
    type item struct{ A [32]byte }
    var done=make(chan int,1)
    func makeView() []byte {
        p:=&item{}
        a:=p.A[:]
        runtime.SetFinalizer(p,func(q *item){done<-int(q.A[0])})
        return a
    }
    func run(cancel bool) {
        ch:=make(chan []byte)
        go func(){ch<-makeView()}()
        a:=<-ch
        runtime.GC()
        a[0]=42
        if cancel {pause()}
    }
    func collect() int {runtime.GC();return <-done}
    `, x.Bindings{"pause": x.Yield{}})
	for _, cancel := range []bool{false, true} {
		i := ixgotest.New(t, p)
		f := ixgotest.Bind(t, i, "run")
		_, err := f.Call(x.Bool(cancel))
		if cancel {
			if err != x.ErrYield {
				t.Fatalf("before cancel: %v", err)
			}
			err = f.Cancel()
		}
		if err != nil {
			t.Fatal(err)
		}
		checkFinalizerCall(t, ixgotest.Bind(t, i, "collect"), 1, 42)
		runtime.KeepAlive(f)
	}
}

func TestFinalizerReflectedViews(t *testing.T) {
	p := ixgotest.Compile(t, `import ("reflect"; "runtime")
	type item struct{ A [32]byte }
	func views() ([]byte, *[32]byte) {
		p:=&item{}
		runtime.SetFinalizer(p,func(q *item){q.A[0]=7})
		field:=reflect.ValueOf(p).Elem().Field(0)
		return field.Bytes(),field.Addr().Interface().(*[32]byte)
	}
	func run() int {
		a,b:=views()
		a[0]=42
		for j:=0;j<4;j++ {runtime.GC()}
		return int(b[0])
	}`, nil)
	ixgotest.CheckScheduled(t, p, 42)
}

func TestFinalizerDroppedFieldAddress(t *testing.T) {
	p := ixgotest.Compile(t, `import "runtime"
 type inner struct{ A [8]int64 }
 type item struct{ B inner }
 var sink *[8]int64
 var done=make(chan int,1)
 func run() int {
  p:=new(item)
  runtime.SetFinalizer(p,func(*item){done<-42})
  sink=&p.B.A
  if sink!=&p.B.A {panic("field identity")}
  sink=nil
  for j:=0;j<5;j++{runtime.GC()}
  select{case v:=<-done:return v;default:return -1}
 }`, nil)
	ixgotest.CheckScheduled(t, p, 42)
}
