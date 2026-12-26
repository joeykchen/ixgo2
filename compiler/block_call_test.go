package compiler

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

const blockCalls = `package main
var total int
func pass(f func()) { f() }
func apply(x int, f func(int) int) int { return f(x) }
func with(f func()) { if f == nil {return}; f() }
func deferCall(f func()) {if f==nil{return};var done bool;defer func(){if !done{total++}}();f();done=true}
func repeat(n int, f func()) { if f!=nil{for i:=0;i<n;i++ { f() }} }
func simple(n int)int{s:=0;for i:=0;i<n;i++{pass(func(){s++})};return s}
func guarded(n int)int{s:=0;for i:=0;i<n;i++{with(func(){s++})};return s}
func times(n int)int{s:=0;for i:=0;i<n;i++{repeat(3,func(){s++})};return s}
func deferred(n int)int{s:=0;for i:=0;i<n;i++{deferCall(func(){s++})};return s}
func transform(n int)int{s:=0;for i:=0;i<n;i++{s+=apply(i,func(j int)int{return j+1})};return s}
func mutate(n int)int{s:=0;for i:=0;i<n;i++{s+=apply(1,func(j int)int{return i+j})};return s}
func entry()int{return simple(5)+guarded(5)+times(5)+deferred(5)+transform(5)+mutate(5)}
`

func TestBlockCaptureIdentity(t *testing.T) {
	const src = blockCalls + `
func retained() bool {
	const n = 7
	count := 0
	var fs []func() int
	for i := 0; i < n; i++ {
		weight := i * 2
		fs = append(fs, func() int { count++; return i + weight + count })
	}
	for i := n-1; i >= 0; i-- {
		if fs[i]() != 3*i + n-i { return false }
	}
	fs = fs[:0]
	for i := 0; i < n; i++ {
		fs = append(fs, func() int { count++; return count })
	}
	for i, f := range fs { if f() != n+i+1 {return false} }
	return count == 2*n
}
`
	for _, p := range programVariants(t, src) {
		bind := bindProgram(t, p)
		for _, name := range []string{"simple", "guarded", "times"} {
			f := bind(name)
			checkPlanAllocations(t, name, func(n int) {
				v, err := f.Call(engine.Int(n))
				if name == "times" {
					n *= 3
				}
				if err != nil || v.Int() != n {
					t.Fatal(name, v, err)
				}
			})
		}
		for _, budget := range []int{1, 3, 8, engine.DefaultBudget} {
			var trace leafTrace
			for name, want := range map[string]any{"entry": 60, "retained": true} {
				if result := trace.run(bind(name), budget); result.result != want {
					t.Fatalf("%s budget %d: %+v", name, budget, result)
				}
			}
		}
	}
}

func TestBlockCalls(t *testing.T) {
	const src = blockCalls + `
func zero() { with(nil); pass(func(){}) }
func bad(){ pass(nil) }
func broken()int { n:=1; return apply(0,func(x int)int{n++;return n/x}) }
func indirect()int {
	x,y:=1,2
	f:=func() {x = x*2+y}
	for i:=0;i<4;i++{f()}
	return x
}
func effect()int {
	n:=1
	f:=func(){n++;total+=n}
	total=0
	pass(f);pass(f);return total
}
func record()int {
	type box struct{x int}
	b:=box{x:7}
	pass(func(){b=box{x:8}})
	return b.x
}
func run()int {zero();return entry()+indirect()+effect()+record()}
`
	plain, err := Compile("state.go", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range engine.CodeOf(plain).Funcs {
		fn.ExecutionPlan = engine.ExecutionPlan{}
	}
	for _, p := range programVariants(t, src) {
		plans := p.ExplainPlan()
		for name, want := range map[string]string{
			"pass": "forward", "apply": "forward", "with": "forward", "simple$1": "closure",
			"repeat": "", "deferCall": "", "broken$1": "", "effect$1": "",
		} {
			if got := namedPlan(t, plans, name).FastPath; got != want {
				t.Errorf("%s: %q, want %q", name, got, want)
			}
		}
		var trace leafTrace
		for _, name := range []string{"run", "bad", "broken"} {
			a, b := bindProgram(t, p)(name), bindProgram(t, plain)(name)
			for limit := 1; limit <= 64; limit++ {
				got, want := trace.run(a, limit), trace.run(b, limit)
				if !reflect.DeepEqual(got, want) || name == "run" && got.result != 119 {
					t.Fatalf("%s with %d steps: got %v, %q; want %v, %q (pc count %d vs %d)", name, limit, got.result, got.fault, want.result, want.fault, len(got.pcs), len(want.pcs))
				}
			}
		}
		f := bindProgram(t, p)("simple")
		var entered, returned int
		engine.State(f).Instance.SetFuncHook(func(engine.DebugInfo) { entered++ }, func(engine.DebugInfo) { returned++ })
		if v, err := f.Call(engine.Int(8)); err != nil || v.Int() != 8 || entered != 17 || returned != 17 {
			t.Fatal(v, err, entered, returned)
		}
		for _, name := range []string{"pass", "simple$1"} {
			entered = 0
			engine.State(f).Instance.SetFuncHookFor([]string{name}, func(engine.DebugInfo) { entered++ }, nil)
			if v, err := f.Call(engine.Int(8)); err != nil || v.Int() != 8 || entered != 8 {
				t.Fatal(name, v, err, entered)
			}
		}
		i, err := p.Instantiate(engine.InstanceConfig{MaxCallFrames: 2})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := i.CallOnce("simple", engine.Int(3)); err == nil || !strings.Contains(err.Error(), "stack limit") {
			t.Fatal(err)
		}
	}
}

func BenchmarkBlockCall(b *testing.B) {
	p, err := Compile("block.go", blockCalls, nil)
	if err != nil {
		b.Fatal(err)
	}
	for _, name := range []string{"simple", "guarded", "times", "deferred", "transform", "mutate"} {
		b.Run(name, func(b *testing.B) {
			f := bindProgram(b, p)(name)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := f.Call(engine.Int(1000)); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
