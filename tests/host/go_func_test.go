package host_test

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func catchPanic(fn func()) (v any) {
	defer func() { v = recover() }()
	fn()
	return nil
}

func TestGoFunc(t *testing.T) {
	p := ixgotest.Compile(t, `
 func counter(n int)func(int)int{return func(x int)int{n+=x;return n}}
 func tail(s string, vals ...int)(string,bool,int){
   if vals==nil{return s,true,0}
   if len(vals)>0{vals[0]++}
   return s,false,len(vals)
 }
 func echo(v any, e error)(any,error){return v,e}
 func use(f func(int)int)int{return f(2)}
 func fail(){panic("script")}
 func spin(){for{}}
 `, nil)
	for _, q := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, q)
		v := ixgotest.Invoke(t, i, "counter", x.Int(1))
		next := ixgotest.GoFunc(t, v.Func()).(func(int) int)
		if next(2) != 3 || ixgotest.Call(t, v.Func(), x.Int(1)).Int() != 4 {
			t.Fatal("lost captures")
		}
		if err := v.Func().Release(); err != nil {
			t.Fatal(err)
		}
		if _, err := v.Func().GoFunc(); !errors.Is(err, x.ErrReleased) {
			t.Fatal(err)
		}
		j := ixgotest.New(t, q)
		forward, err := j.BindCallback(next)
		if err != nil {
			t.Fatal(err)
		}
		if got := ixgotest.Invoke(t, j, "use", forward).Int(); got != 6 {
			t.Fatal(got)
		}
		if _, err := ixgotest.Bind(t, i, "use").GoFunc(); err == nil {
			t.Fatal("exported private callback representation")
		}
		tail := ixgotest.GoFunc(t, ixgotest.Bind(t, i, "tail")).(func(string, ...int) (string, bool, int))
		if s, n, z := tail("a"); s != "a" || !n || z != 0 {
			t.Fatal(s, n, z)
		}
		data := []int{7}
		if s, n, z := tail("b", data...); s != "b" || n || z != 1 || data[0] != 8 {
			t.Fatal(s, n, z, data)
		}
		if _, n, _ := tail("c", []int{}...); n {
			t.Fatal("lost explicit empty slice")
		}
		echo := ixgotest.GoFunc(t, ixgotest.Bind(t, i, "echo")).(func(any, error) (any, error))
		if a, b := echo(nil, nil); a != nil || b != nil {
			t.Fatal(a, b)
		}
		e := errors.New("hello")
		if a, b := echo(5, e); a != 5 || b != e {
			t.Fatal(a, b)
		}
		fault, ok := catchPanic(ixgotest.GoFunc(t, ixgotest.Bind(t, i, "fail")).(func())).(*x.PanicError)
		if !ok || fault.Value != "script" {
			t.Fatal(fault)
		}
		spin := ixgotest.Bind(t, i, "spin")
		spin.Budget = 10
		loop := ixgotest.GoFunc(t, spin).(func())
		for range 2 {
			if v := catchPanic(loop); v != x.ErrBudget {
				t.Fatal(v)
			}
		}
	}
}

func TestGoFuncReentry(t *testing.T) {
	var recurse func(int) int
	p := ixgotest.Compile(t, `func f(n int)int{if n<=0{return 1};return n*other(n-1)}`, x.Bindings{"other": func(n int) int { return recurse(n) }})
	recurse = ixgotest.GoFunc(t, ixgotest.Func(t, p, "f")).(func(int) int)
	if n := recurse(5); n != 120 {
		t.Fatal(n)
	}
}

func TestGoFuncVoid(t *testing.T) {
	var step func()
	h := x.Bindings{"again": func() { step() }, "pause": x.Yield{}}
	p := ixgotest.Compile(t, `
		var Count int
		func Make() func() {
			n:=0
			return func(){
				n++
				if n==1 { again() }
				if n==3 { pause() }
				if n==4 { select{} }
				Count+=n
			}
		}`, h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		i := ixgotest.New(t, q)
		f := ixgotest.Invoke(t, i, "Make").Func()
		step = ixgotest.GoFunc(t, f).(func())
		if err := f.Release(); err != nil {
			t.Fatal(err)
		}
		enters, leaves := 0, 0
		i.SetFuncHook(func(x.DebugInfo) { enters++ }, func(x.DebugInfo) { leaves++ })
		step()
		if got := catchPanic(step); got != x.ErrYield {
			t.Fatal(got)
		}
		if got := catchPanic(step); got != x.ErrWouldBlock {
			t.Fatal(got)
		}
		i.Abort()
		step()
		if err := i.RunInit(); err != nil {
			t.Fatal(err)
		}
		step()
		if v, _ := i.Global("Count"); v.Int() != 9 || enters < 5 || enters != leaves {
			t.Fatalf("count=%v, entries=%d, exits=%d", v, enters, leaves)
		}
	}
}

func TestGoFuncVoidHostPanic(t *testing.T) {
	var i *x.Instance
	calls := 0
	fail := errors.New("host failure")
	h := x.Bindings{"visit": func() {
		if err := i.RunInit(); err != x.ErrBusy {
			t.Errorf("RunInit during call: %v", err)
		}
		calls++
		if calls == 1 {
			panic(fail)
		}
	}}
	p := ixgotest.Compile(t, `func run(){ visit() }`, h)
	i = ixgotest.New(t, p)
	run := ixgotest.GoFunc(t, ixgotest.Bind(t, i, "run")).(func())
	if got := catchPanic(run); got != fail {
		t.Fatalf("host panic: %v", got)
	}
	run()
	if err := i.RunInit(); err != nil || calls != 2 {
		t.Fatalf("calls=%d, RunInit: %v", calls, err)
	}
}

func TestGoFuncNativeArguments(t *testing.T) {
	p := ixgotest.Compile(t, `
    import "io"
    func write(n *int, w io.Writer, dst *any) int {
        if n==nil || w==nil {return -1}
        added,err:=w.Write([]byte("ok"))
        if err!=nil {return 0}
        *n+=added
        *dst=*n
        return *n
    }
    func move(a [2]int, src <-chan int, dst chan<- int, m map[string]int) ([2]int,map[string]int) {
        a[0]+=<-src
        if m!=nil {m["x"]=a[0]}
        dst<-a[0]
        return a,m
    }
    func private(m map[int][]string) {}
    func copied(m map[int]uint8) {}
    `, nil)
	for _, q := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, q)
		write := ixgotest.GoFunc(t, ixgotest.Bind(t, i, "write")).(func(*int, io.Writer, *any) int)
		var buf bytes.Buffer
		n := 40
		var dst any
		if write(nil, &buf, &dst) != -1 || write(&n, nil, &dst) != -1 || write(&n, &buf, &dst) != 42 || dst != 42 || n != 42 || buf.String() != "ok" {
			t.Fatal(n, dst, buf.String())
		}
		move := ixgotest.GoFunc(t, ixgotest.Bind(t, i, "move")).(func([2]int, <-chan int, chan<- int, map[string]int) ([2]int, map[string]int))
		ch := make(chan int, 1)
		a := [2]int{40}
		m := map[string]int{}
		for _, arg := range []map[string]int{m, nil} {
			ch <- 2
			got, ret := move(a, ch, ch, arg)
			if got[0] != 42 || a[0] != 40 || <-ch != 42 || (ret == nil) != (arg == nil) {
				t.Fatal(got, a, ret)
			}
			if ret != nil {
				if m["x"] != 42 {
					t.Fatal("map argument copied")
				}
				ret["x"]++
				if m["x"] != 43 {
					t.Fatal("map result copied")
				}
			}
		}
		if _, err := i.Bind("private"); err == nil {
			t.Fatal("exposed a private map")
		}
		if _, err := ixgotest.Bind(t, i, "copied").GoFunc(); err == nil {
			t.Fatal("exported a snapshot map")
		}
	}
}
