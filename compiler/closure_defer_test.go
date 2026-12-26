package compiler

import (
	"reflect"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

const deferredSrc = `package main
var total int
func add(n int) { defer func(){ total += n }() }
func sum(n int)int {total=0;for j:=0;j<n;j++{add(1)};return total}
func nested(n int)(out int) {
	for i:=0;i<n;i++ { x:=i;defer func(){out=out*10+x}();x++ }
	return
}
func hold()(out int){
	n:=1
	defer func(){out+=n}()
	defer func(){n=39}()
	defer func(){if recover()!=nil{out=3}}()
	panic(7)
}
func wide()int{a,b,c:=1,2,3; defer func(){total+=a+b+c}();c++;return a+b+c}
func param(x,y int){defer func(n int){total+=x+n}(y); y++}
func entry()int {total=0;wide();param(1,2);return nested(3)+hold()+total}
`

// Exercise the plan and its budget fallback in both source and relinked code.
// The deferred calls outlive loop variables and observe mutations in LIFO order.
func TestDeferredClosureFrames(t *testing.T) {
	p, err := Compile("defer.go", deferredSrc, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range engine.CodeOf(p).Funcs {
		fn.ExecutionPlan = engine.ExecutionPlan{}
	}
	var trace leafTrace
	for _, prog := range programVariants(t, deferredSrc) {
		for _, name := range []string{"add", "nested", "hold", "wide", "param"} {
			fn := compiledFunc(prog, name)
			if !slices.ContainsFunc(fn.ExecutionCode(), func(in engine.Instruction) bool { return in.Op == engine.OpClosureCall }) {
				t.Fatalf("%s: no deferred closure plan", name)
			}
		}
		fast, slow := bindProgram(t, prog)("entry"), bindProgram(t, p)("entry")
		for budget := 1; budget <= 64; budget++ {
			a, b := trace.run(fast, budget), trace.run(slow, budget)
			if a.result != 373 || !reflect.DeepEqual(a, b) {
				t.Fatalf("budget %d: %+v, %+v", budget, a, b)
			}
		}
	}
}

func BenchmarkDeferredClosure(b *testing.B) {
	p, err := Compile("defer.go", deferredSrc, nil)
	if err != nil {
		b.Fatal(err)
	}
	for _, name := range []string{"sum", "nested", "hold", "wide"} {
		b.Run(name, func(b *testing.B) {
			f := bindProgram(b, p)(name)
			var args []engine.Value
			switch name {
			case "sum":
				args = []engine.Value{engine.Int(1000)}
			case "nested":
				args = []engine.Value{engine.Int(8)}
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := f.Call(args...); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestFrameCellLifetime(t *testing.T) {
	const src = deferredSrc + `
var ptr *int
var saved func() int
func savePtr(x int){defer func(){ptr=&x}()}
func saveBefore(x int){ptr=&x;defer func(){total+=x}()}
func saveArg(x *int){ptr=x}
func saveAsArg(x int){defer func(){total+=x}();saveArg(&x)}
func saveFunc(x int){defer func(){saved=func()int{x++;return x}}()}
func rec(n int)(r int){
	defer func(){r+=n}()
	if n>0{return rec(n-1)}
	return
}
func immediate(n int)int { sum:=0;for i:=0;i<n;i++{ func(){sum++}() };return sum }
func escaped()bool{
	saveBefore(1);a:=ptr;saveBefore(2)
	saveAsArg(3);b:=ptr;saveAsArg(4)
	savePtr(3);old:=ptr;savePtr(5)
	saveFunc(7);first:=saved;saveFunc(11)
	return *a==1&&*b==3&&*old==3&&*ptr==5&&old!=ptr&&first()==8&&saved()==12&&first()==9
}
func many()int{return rec(64)+nested(3)+immediate(10)}
`
	for _, p := range programVariants(t, src) {
		bind := bindProgram(t, p)
		for _, name := range []string{"sum", "immediate"} {
			f := bind(name)
			checkPlanAllocations(t, name, func(n int) {
				v, err := f.Call(engine.Int(n))
				if err != nil || v.Int() != n {
					t.Fatal(name, n, v, err)
				}
			})
		}
		for _, n := range []int{1, 3, 7, engine.DefaultBudget} {
			if v, err := invokeGoParity(bind("escaped"), n); err != nil || !v.Bool() {
				t.Fatal(n, v, err)
			}
			var trace leafTrace
			if got := trace.run(bind("many"), n); got.result != 2411 {
				t.Fatalf("budget %d: %v %s", n, got.result, got.fault)
			}
		}
		f := bind("many")
		f.Budget = 7
		if _, err := f.Call(); err != engine.ErrBudget {
			t.Fatal(err)
		}
		i := engine.State(f).Instance
		i.SetDebug(func(engine.DebugInfo) {})
		f.Budget = engine.DefaultBudget
		if v, err := f.Resume(); err != nil || v.Int() != 2411 {
			t.Fatal(v, err)
		}
		i.SetDebug(nil)
		f.Budget = 11
		if _, err := f.Call(); err != engine.ErrBudget {
			t.Fatal(err)
		}
		if err := f.Cancel(); err != nil {
			t.Fatal(err)
		}
		if v, err := invokeGoParity(f, engine.DefaultBudget); err != nil || v.Int() != 2411 {
			t.Fatal(v, err)
		}
	}
}
