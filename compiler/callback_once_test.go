package compiler

import (
	"context"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

const onceSource = `package main
func visit(int,func(int)int)int
func simple()int{return visit(39,func(n int)int{return n+2})}
func read()int{x:=2;return visit(39,func(n int)int{return n+x})}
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

func currentGoroutine() string {
	var b [128]byte
	return strings.Fields(string(b[:runtime.Stack(b[:], false)]))[1]
}

func TestSynchronousCallback(t *testing.T) {
	var gotID string
	var trace leafTrace
	observe := func() { gotID = currentGoroutine(); trace.events = append(trace.events, "visit") }
	spec := visitSpec(engine.EffectCallbackOnce, observe)
	p, q := hostPrograms(t, "state.go", onceSource, engine.Bindings{"visit": spec})
	spec.Effect = engine.EffectUnknown
	ref := relinkHostProgram(t, p, engine.Bindings{"visit": spec})
	for _, prog := range []*engine.Program{p, q} {
		bind := bindProgram(t, prog)
		start := currentGoroutine()
		for _, name := range []string{"simple", "read"} {
			gotID = ""
			if v, err := bind(name).Call(); err != nil || v.Int() != 42 || start != gotID {
				t.Fatalf("%s result=%v error=%v goroutine=%s want=%s", name, v, err, gotID, start)
			}
		}
		for _, name := range []string{"simple", "read", "optional", "delayed", "skip", "boom", "after"} {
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

func TestSynchronousCallbackMutation(t *testing.T) {
	const src = `package main
func step(func())
func count()int{n:=0;for range 10{step(func(){n++})};return n}
`
	var inside string
	spec := engine.HostFunc[func(func())](func(f engine.CallFrame) { inside = currentGoroutine(); f.Callback(0)() })
	spec.Effect = engine.EffectCallbackOnce
	p, q := hostPrograms(t, "state.go", src, engine.Bindings{"step": spec})
	spec.Effect = engine.EffectUnknown
	ref := bindProgram(t, relinkHostProgram(t, p, engine.Bindings{"step": spec}))("count")
	for _, prog := range []*engine.Program{p, q} {
		var trace leafTrace
		f := bindProgram(t, prog)("count")
		inside = ""
		if v, err := f.Call(); err != nil || v.Int() != 10 || inside != currentGoroutine() {
			t.Fatal("captured callback", v, err, inside)
		}
		for n := 1; n <= 32; n++ {
			got, want := trace.run(f, n), trace.run(ref, n)
			if !reflect.DeepEqual(got, want) || got.result != 10 {
				t.Fatalf("budget %d: %+v vs %+v", n, got, want)
			}
		}
	}
}

func TestSynchronousCallbackAbort(t *testing.T) {
	for _, effect := range []engine.HostEffect{engine.EffectUnknown, engine.EffectCallbackOnce} {
		var i *engine.Instance
		var after, cleaned int
		var stop func()
		spec := engine.HostFunc[func(func(int) int)](func(f engine.CallFrame) {
			defer func() { cleaned++ }()
			stop()
			f.Callback(0)(engine.Int(1))
			after++
		})
		spec.Effect = effect
		p, err := Compile("state.go", `package main
func visit(func(int)int)
func run(){visit(func(x int)int{return x+1})}`, engine.Bindings{"visit": spec})
		if err != nil {
			t.Fatal(err)
		}
		f := bindProgram(t, p)("run")
		i = engine.State(f).Instance
		ctx, cancel := context.WithCancel(context.Background())
		stop = cancel
		if _, err := f.CallContext(ctx); err != context.Canceled || after != 0 || cleaned != 1 {
			t.Fatalf("cancel effect=%d error=%v after=%d cleaned=%d", effect, err, after, cleaned)
		}
		stop = i.Abort
		cleaned = 0
		if _, err := f.Call(); err != nil || after != 0 || cleaned != 1 {
			t.Fatalf("effect=%d error=%v after=%d cleaned=%d", effect, err, after, cleaned)
		}
	}
}

func TestSynchronousCallbackBinding(t *testing.T) {
	for _, spec := range []engine.HostSpec{
		engine.HostFunc[func()](func(engine.CallFrame) {}),
		engine.HostFunc[func(func(), func())](func(engine.CallFrame) {}),
		{GoFunc: (func(func()))(nil), Invoke: func(engine.CallFrame) {}, Async: true},
	} {
		spec.Effect = engine.EffectCallbackOnce
		if _, err := engine.BindNative("invalid", spec); err == nil {
			t.Fatal("accepted malformed callback binding")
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
