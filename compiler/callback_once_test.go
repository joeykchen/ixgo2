package compiler

import (
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

const onceSource = `package main
func visit(int,func(int)int)int
func simple()int{return visit(39,func(n int)int{return n+2})}
func skip()int{return visit(-1,func(n int)int{return n})}
func optional()int{return visit(1,nil)}
func boom()int{return visit(1,func(n int)int{panic("fault")})}
func after()int{return visit(2,func(n int)int{return n+1})}
func delayed()int{return visit(1,func(n int)int{for i:=0;i<n;i++{n+=0};return n})}
func batch(n int)int{s:=0;for i:=0;i<n;i++{s+=simple()};return s}
`

func visitSpec(effect engine.HostEffect, observe func()) engine.HostSpec {
	spec := engine.HostFunc[func(int, func(int) int) int](func(f engine.CallFrame) {
		if observe != nil {
			observe()
		}
		n, cb := f.Int(0), f.Callback(1)
		if n < 0 || cb == nil {
			f.SetInt(0, 0)
			return
		}
		v := cb(engine.Int(n))[0].Int()
		if n == 2 {
			panic("host after callback")
		}
		f.SetInt(0, v+1)
	})
	spec.Effect = effect
	return spec
}

func TestSynchronousCallback(t *testing.T) {
	id := func() string { var b [128]byte; return strings.Fields(string(b[:runtime.Stack(b[:], false)]))[1] }
	var gotID string
	var trace leafTrace
	observe := func() { gotID = id(); trace.events = append(trace.events, "visit") }
	spec := visitSpec(engine.EffectCallbackOnce, observe)
	p, q := hostPrograms(t, "state.go", onceSource, engine.Bindings{"visit": spec})
	spec.Effect = engine.EffectUnknown
	ref := relinkHostProgram(t, p, engine.Bindings{"visit": spec})
	for _, prog := range []*engine.Program{p, q} {
		bind := bindProgram(t, prog)
		start := id()
		if v, err := bind("simple").Call(); err != nil || v.Int() != 42 || start != gotID {
			t.Fatalf("result=%v error=%v goroutine=%s want=%s", v, err, gotID, start)
		}
		for _, name := range []string{"simple", "optional", "delayed", "skip", "boom", "after"} {
			fast, slow := bind(name), bindProgram(t, ref)(name)
			for budget := 1; budget <= 32; budget++ {
				x, y := trace.run(fast, budget), trace.run(slow, budget)
				if !reflect.DeepEqual(x, y) {
					t.Fatalf("%s budget %d: %+v vs %+v", name, budget, x, y)
				}
			}
		}
		f := bind("simple")
		var calls int
		engine.State(f).Instance.SetFuncHookFor([]string{"simple$1"}, func(engine.DebugInfo) { calls++ }, nil)
		if v, err := f.Call(); err != nil || v.Int() != 42 || calls != 1 {
			t.Fatal(v, err, calls)
		}
	}
}

func BenchmarkSynchronousCallback(b *testing.B) {
	for _, test := range []struct {
		name   string
		effect engine.HostEffect
	}{
		{"park", engine.EffectUnknown}, {"once", engine.EffectCallbackOnce},
	} {
		b.Run(test.name, func(b *testing.B) {
			p, err := Compile("state.go", onceSource, engine.Bindings{"visit": visitSpec(test.effect, nil)})
			if err != nil {
				b.Fatal(err)
			}
			f := bindProgram(b, p)("batch")
			b.ReportAllocs()
			for b.Loop() {
				if v, err := f.Call(engine.Int(100)); err != nil || v.Int() != 4200 {
					b.Fatal(v, err)
				}
			}
		})
	}
}
