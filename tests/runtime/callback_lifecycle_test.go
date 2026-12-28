package runtime_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// A host must finish its defer even when no more script code may run.
// After registration returns its saved callback can run independently.
func TestCallbackDuringHostCleanup(t *testing.T) {
	var cancel context.CancelFunc
	var saved func()
	var cleanups, effects int
	b := x.Bindings{
		"pause":  x.Yield{},
		"stop":   func() { cancel() },
		"effect": func() { effects++ },
		"visit": func(start, cleanup func()) {
			saved = cleanup
			defer func() { cleanup(); cleanups++ }()
			start()
		},
	}
	const src = `
		func run() { visit(func(){},effect) }
		func paused() { visit(func(){pause()},effect) }
		func blocked() { visit(func(){select{}},effect) }
		func busy() { visit(func(){for{}},effect) }
		func canceled() { visit(func(){stop()},effect) }
	`
	for _, p := range asyncPrograms(t, src, b) {
		for _, tc := range []struct {
			name   string
			reason error
			want   int
		}{
			{"run", nil, 1},
			{"paused", x.ErrYield, 0},
			{"blocked", x.ErrWouldBlock, 0},
			{"busy", x.ErrBudget, 0},
			{"canceled", context.Canceled, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cleanups, effects, saved = 0, 0, nil
				i, err := p.NewWithConfig(x.InstanceConfig{Budget: 256})
				if err != nil {
					t.Fatal(err)
				}
				if tc.reason == context.Canceled {
					var ctx context.Context
					ctx, cancel = context.WithCancel(context.Background())
					defer cancel()
					_, err = ixgotest.Bind(t, i, tc.name).CallContext(ctx)
				} else {
					_, err = i.CallOnce(tc.name)
				}
				if err != tc.reason || cleanups != 1 || effects != tc.want || saved == nil {
					t.Fatalf("call=%v cleanups=%d effects=%d", err, cleanups, effects)
				}
				saved()
				if effects != tc.want+1 {
					t.Fatal("saved callback", effects)
				}
			})
		}
	}
}

type CleanupRecord struct{ N int }

func TestTypedCallbackLifecycle(t *testing.T) {
	var ready func() bool
	var next func()
	var result bool
	b := x.Bindings{
		"pause": x.Yield{},
		"visit": x.HostFunc[func(func() bool, func())](func(f x.CallFrame) {
			ready, next = f.Condition(0), f.Action(1)
			if ready != nil && next != nil {
				defer func() { result = ready() }()
				next()
			}
		}),
	}
	const src = `
		func empty(){visit(nil,nil)}
		func run(){n:=0;visit(func()bool{return n==1},func(){n++})}
		func stop(){visit(func()bool{return true},func(){pause()})}
	`
	for _, p := range asyncPrograms(t, src, b) {
		i := ixgotest.New(t, p)
		ixgotest.Invoke(t, i, "run")
		if !result || !ready() {
			t.Fatal("lost synchronous result or retained condition")
		}
		next()
		if ready() {
			t.Fatal("lost shared capture")
		}
		ixgotest.Invoke(t, i, "empty")
		if ready != nil || next != nil {
			t.Fatal("non-nil adapter for nil callback")
		}
		f := ixgotest.Bind(t, i, "stop")
		if _, err := f.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
		if err := f.Cancel(); err != nil || result || !ready() {
			t.Fatal("condition during and after cancellation", err, result)
		}
	}
}

func TestStoppedListener(t *testing.T) {
	var notify func(int)
	b := x.Bindings{
		"pause": x.Yield{},
		"visit": x.HostFunc[func(func(int))](func(f x.CallFrame) {
			notify = x.HostListener(f, 0, x.Int)
			defer notify(2)
			notify(1)
		}),
	}
	const src = `var n int
	func run(){visit(func(k int){ if k==1 {pause()}; n+=k })}
	func count()int{return n}`
	for _, p := range asyncPrograms(t, src, b) {
		i := ixgotest.New(t, p)
		f := ixgotest.Bind(t, i, "run")
		if _, err := f.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
		if err := f.Cancel(); err != nil {
			t.Fatal(err)
		}
		notify(3)
		if n := ixgotest.Invoke(t, i, "count").Int(); n != 3 {
			t.Fatal("unexpected listener effects during or after cancellation", n)
		}
	}
}

func TestStoppedCallbackResults(t *testing.T) {
	var scalar, effects int
	var multi []x.Value
	b := x.Bindings{
		"pause":  x.Yield{},
		"effect": func() { effects++ },
		"visit": func(start func(), cleanup func(int) int) {
			defer func() { scalar = cleanup(42) }()
			start()
		},
		"host.Record": reflect.TypeFor[CleanupRecord](),
		"host.Apply": x.HostFunc[func(func(), func() (CleanupRecord, func(), [2]int, bool))](func(f x.CallFrame) {
			start, cleanup := f.Callback(0), f.Callback(1)
			defer func() { multi = cleanup() }()
			start()
		}),
	}
	const src = `import "host"
		func scalar(){ visit(func(){pause()},func(n int)int{effect();return n}) }
		func multi(){ host.Apply(func(){pause()},func()(host.Record,func(),[2]int,bool){
			effect();return host.Record{42},effect,[2]int{1,2},true
		}) }
	`
	for _, p := range asyncPrograms(t, src, b) {
		scalar, multi, effects = -1, nil, 0
		for _, name := range []string{"scalar", "multi"} {
			f := ixgotest.Func(t, p, name)
			if _, err := f.Call(); err != x.ErrYield {
				t.Fatal(err)
			}
			if err := f.Cancel(); err != nil {
				t.Fatal(err)
			}
		}
		if effects != 0 || scalar != 0 || len(multi) != 4 || multi[0].Interface() != (CleanupRecord{}) ||
			multi[1].Func() != nil || multi[2].Interface() != ([2]int{}) || multi[3].Bool() {
			t.Fatal(effects, scalar, multi)
		}
	}
}

// A callback can be requested by its registering host or a nested plain host.
// Only a panic from Go itself should bypass recover, even for the same payload.
func TestCallbackFaultOrigin(t *testing.T) {
	const limit = "script stack limit exceeded"
	var fire func()
	b := x.Bindings{
		"visit": func(cb func()) { cb() },
		"fail":  func(func()) { panic(limit) },
		"bus":   func(start, event func()) { fire = event; start() },
		"fire":  func() { fire() },
	}
	const src = `
		func direct()(ok bool){
			defer func(){ok=recover()=="script stack limit exceeded"}()
			visit(func(){})
			return
		}
		func nested()(ok bool){
			defer func(){ok=recover()=="script stack limit exceeded"}()
			bus(func(){fire()},func(){})
			return
		}
		func uncaught(){visit(func(){})}
		func host(){defer func(){recover()}();fail(func(){})}
	`
	for _, p := range asyncPrograms(t, src, b) {
		bind := func(name string, frames int) *x.Func {
			t.Helper()
			i, err := p.NewWithConfig(x.InstanceConfig{MaxCallFrames: frames})
			if err != nil {
				t.Fatal(err)
			}
			return ixgotest.Bind(t, i, name)
		}
		for name, frames := range map[string]int{"direct": 2, "nested": 3} {
			f := bind(name, frames)
			for _, propagate := range []bool{false, true} {
				f.PropagateHostPanics = propagate
				if v, err := f.Call(); err != nil || !v.Bool() {
					t.Fatalf("%s propagate=%v result=%v err=%v", name, propagate, v, err)
				}
			}
		}
		got := callbackPanic(ixgotest.GoFunc(t, bind("uncaught", 2)).(func()))
		if fault, ok := got.(*x.PanicError); !ok || fault.Value != limit || fault.Function != "uncaught" || !fault.Position.IsValid() {
			t.Fatalf("script panic = %T %v", got, got)
		}
		if got := callbackPanic(ixgotest.GoFunc(t, bind("host", 2)).(func())); got != limit {
			t.Fatalf("host panic = %T %v", got, got)
		}
	}
}
