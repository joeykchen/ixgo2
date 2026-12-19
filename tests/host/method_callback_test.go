package host_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestMethodCallbackSteps(t *testing.T) {
	var saved func()
	host := x.MethodCallback{Name: "Step", Invoke: func(run func()) {
		saved = run
		run()
		run()
	}}
	p := ixgotest.Compile(t, `
    var ticks int
    type Counter struct { n int }
    func (c *Counter) Step(){
        for range 8 { c.n++; ticks++ }
    }
    type Outer struct { Counter }
    func visit(any)
    func test()int{
        c:=Outer{}
        visit(&c)
        return c.n
    }`, x.Bindings{"visit": host})
	inst := ixgotest.New(t, p)
	f := ixgotest.Bind(t, inst, "test")
	f.Budget = 1
	out, err := f.Call()
	previous := 0
	for n := 0; err == x.ErrBudget && n < 1000; n++ {
		v, _ := inst.Global("ticks")
		if v.Int() > previous+1 {
			t.Fatalf("step %d ran %d increments", n, v.Int()-previous)
		}
		previous = v.Int()
		out, err = f.Resume()
	}
	if err != nil || out.Int() != 16 || previous != 16 {
		t.Fatalf("got %v %v ticks=%d", out, err, previous)
	}
	saved()
	if v, _ := inst.Global("ticks"); v.Int() != 24 {
		t.Fatal(v)
	}
}

func TestMethodCallbackSet(t *testing.T) {
	misses := 0
	host := x.MethodCallback{Name: "Update", Invoke: func(run func()) {
		if run == nil {
			misses++
			return
		}
		run()
		run()
	}}
	p := ixgotest.Compile(t, `
    var count int
    type Value struct{ v int }
    func (v Value) Update(){v.v++; count+=v.v}
    type Pointer struct{}
    func(p *Pointer) Update(){if p==nil{count++}}
    type Param int
    func(Param) Update(int){}
    type Result int
    func(Result) Update() int{return 3}
    func visit(interface{})
    func test()int{
        visit(Value{5})
        var p *Pointer
        visit(p)
        visit(Pointer{})
        visit(nil)
        visit(8)
        visit(Param(1))
        visit(Result(2))
        return count
    }`, x.Bindings{"visit": host})
	if got := ixgotest.Run(t, p, "test").Int(); got != 14 || misses != 5 {
		t.Fatalf("result %d, missing methods %d", got, misses)
	}
}

func TestMethodCallbackCancel(t *testing.T) {
	closed := 0
	host := x.MethodCallback{Name: "Run", Invoke: func(run func()) {
		defer func() { closed++ }()
		run()
	}}
	p := ixgotest.Compile(t, `
        type Task struct{bad bool}
        func (task Task) Run(){
            if task.bad{panic(17)}
            pause()
        }
        func invoke(any)
        func hold(){invoke(Task{})}
        func fail()(v int){
            defer func(){v=recover().(int)}()
            invoke(Task{true})
            return
        }`, x.Bindings{"invoke": host, "pause": x.Yield{}})
	inst := ixgotest.New(t, p)
	f := ixgotest.Bind(t, inst, "hold")
	for range 2 {
		if _, err := f.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
		if err := f.Cancel(); err != nil {
			t.Fatal(err)
		}
	}
	if got := ixgotest.Invoke(t, inst, "fail").Int(); got != 17 || closed != 3 {
		t.Fatalf("caught %d, closed %d", got, closed)
	}
}

func TestMethodCallbackValidation(t *testing.T) {
	each := func(run func()) {}
	for _, test := range []struct {
		sig, name string
		fn        func(func())
	}{
		{"(any)", "hidden", each}, {"(any)", "Name()", each}, {"(any)", "Run", nil},
		{"(any) int", "Run", each}, {"(int)", "Run", each}, {"(func())", "Run", each},
	} {
		_, err := compiler.Compile("bad.go", "package main;func Visit"+test.sig, x.Bindings{"Visit": x.MethodCallback{Name: test.name, Invoke: test.fn}})
		if err == nil {
			t.Errorf("accepted %+v", test)
		}
	}
}

func TestMethodCallbackOwner(t *testing.T) {
	invoked := 0
	host := x.MethodCallback{Name: "Visit", Invoke: func(run func()) { invoked++; run() }}
	p := ixgotest.Compile(t, `
    type Item struct{}
    func (Item) Visit(){}
    func item() []any{return []any{Item{}}}
    func enter(any)
    func test(v any){enter(v)}
    `, x.Bindings{"enter": host})
	owner, other := ixgotest.New(t, p), ixgotest.New(t, p)
	item := x.Any(ixgotest.Invoke(t, owner, "item").Anys()[0])
	ixgotest.Invoke(t, owner, "test", item)
	if _, err := ixgotest.Bind(t, other, "test").Call(item); err == nil || !strings.Contains(err.Error(), "another instance") || invoked != 1 {
		t.Fatalf("got %v after %d invocations", err, invoked)
	}
}
