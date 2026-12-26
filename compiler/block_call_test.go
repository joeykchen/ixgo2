package compiler

import (
	"github.com/joeykchen/ixgo2/internal/engine"
	"testing"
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
func remember(n int) bool {
	count := 0
	var fs []func() int
	for i := 0; i < n; i++ {
		weight := i * 2
		fs = append(fs, func() int { count++; return i + weight + count })
	}
	for i := n-1; i >= 0; i-- {
		if fs[i]() != 3*i + n-i { return false }
	}
	return count == n
}
func share(n int)int{
	var fs []func() int
	x:=0
	for i:=0;i<n;i++{
		fs=append(fs,func()int{x++;return x})
	}
	for i:=0;i<n;i++{if fs[i]()!=i+1{return -1}}
	return x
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
			for name, want := range map[string]int{"entry": 60, "share": 7, "mutate": 28} {
				args := []engine.Value{engine.Int(7)}
				if name == "entry" {
					args = nil
				}
				if result := trace.run(bind(name), budget, args...); result.result != want {
					t.Fatalf("%s budget %d: %+v", name, budget, result)
				}
			}
			f := bind("remember")
			f.Budget = budget
			v, err := f.Call(engine.Int(7))
			for err == engine.ErrBudget {
				v, err = f.Resume()
			}
			if err != nil || !v.Bool() {
				t.Fatal(v, err)
			}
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
