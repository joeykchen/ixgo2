package runtime_test

import (
	"errors"
	"go/token"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func trackedProgram(t *testing.T, tracker *x.ExecutionTracker, src string, h x.Bindings) *x.Instance {
	t.Helper()
	p, err := (compiler.Options{ExecutionTracker: tracker}).CompileFiles(map[string]string{"execution.go": "package main\n" + src}, h)
	if err != nil {
		t.Fatal(err)
	}
	return ixgotest.New(t, p)
}

func TestReplTrackerInstall(t *testing.T) {
	r := compiler.NewRepl(nil)
	if _, _, err := r.Eval("var n int"); err != nil {
		t.Fatal(err)
	}
	r.Instance().SetDebug(nil)
	var seen bool
	r.Options.ExecutionTracker = x.NewExecutionTracker(func(e x.ExecutionPosition) {
		if !e.Clear {
			seen = true
		}
	})
	if _, _, err := r.Eval("func twice(n int) int { return 2*n }"); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		seen = false
		v := ixgotest.Invoke(t, r.Instance(), "twice", x.Int(21))
		if v.Int() != 42 || !seen {
			t.Errorf("twice returned %v, tracked=%v", v, seen)
		}
	}
	check()
	r.Options.ExecutionTracker = nil
	var fault *x.PanicError
	if _, _, err := r.Eval("func init() { panic(1) }"); !errors.As(err, &fault) || fault.Value != 1 {
		t.Fatalf("expected initializer panic(1), got %v", err)
	}
	check()
}

func TestExecutionTrackerRepeated(t *testing.T) {
	for _, repeated := range []bool{true, false} {
		var positions, debug []token.Position
		var clears int
		tracker := x.NewExecutionTracker(func(e x.ExecutionPosition) {
			if e.Clear {
				clears++
				return
			}
			positions = append(positions, e.Position)
		}, x.ExecutionOptions{ReportRepeated: repeated})
		i := trackedProgram(t, tracker, `func Root(n int)int{ if n==0{return n};return Root(n-1)+1 }`, nil)
		run := func(hook func(x.DebugInfo)) []token.Position {
			t.Helper()
			i.SetDebug(hook)
			positions, clears = nil, 0
			if v := ixgotest.Invoke(t, i, "Root", x.Int(4)); v.Int() != 4 || clears != 1 {
				t.Fatalf("result=%v clears=%d", v, clears)
			}
			return positions
		}
		both := run(func(info x.DebugInfo) { debug = append(debug, info.Position) })
		tracked := run(nil)
		if len(debug) < 2 {
			t.Fatal(debug)
		}
		if !repeated {
			debug = debug[:1]
		}
		if !slices.Equal(both, debug) || !slices.Equal(tracked, debug) {
			t.Fatalf("repeated=%v both=%v tracked=%v debug=%v", repeated, both, tracked, debug)
		}
		tracker.Close()
	}
}

func TestExecutionTrackerSuspend(t *testing.T) {
	var events []x.ExecutionPosition
	tr := x.NewExecutionTracker(func(e x.ExecutionPosition) { events = append(events, e) }, x.ExecutionOptions{TrackStack: true})
	i := trackedProgram(t, tr, `func Root(n int) { pause(); if n>0 { Root(n-1) } }`, x.Bindings{"pause": x.Yield{}})
	f := ixgotest.Bind(t, i, "Root")
	for range 2 {
		_, err := f.Call(x.Int(3))
		for depth := 1; depth <= 4; depth++ {
			if err != x.ErrYield || len(events) == 0 || len(events[len(events)-1].Stack) != depth {
				t.Fatal(depth, err, events)
			}
			_, err = f.Resume()
		}
		if err != nil || !events[len(events)-1].Clear || len(events[0].Stack) != 1 {
			t.Fatal(err, events)
		}
	}
	if _, err := f.Call(x.Int(2)); err != x.ErrYield {
		t.Fatal(err)
	}
	if err := f.Cancel(); err != nil || !events[len(events)-1].Clear {
		t.Fatal(events, err)
	}
	n := len(events)
	tr.Close()
	if len(events) != n {
		t.Fatal("already cleared", events)
	}
}

func TestFunctionHooksOnCancel(t *testing.T) {
	i := trackedProgram(t, nil, `func Root(){ child() };func child(){ pause() }`, x.Bindings{"pause": x.Yield{}})
	f := ixgotest.Bind(t, i, "Root")
	var calls []string
	i.SetFuncHook(func(d x.DebugInfo) { calls = append(calls, "+"+d.Function) }, func(d x.DebugInfo) { calls = append(calls, "-"+d.Function) })
	for _, cancel := range []bool{true, false} {
		calls = nil
		if _, err := f.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
		if cancel {
			if err := f.Cancel(); err != nil {
				t.Fatal(err)
			}
		} else if _, err := f.Resume(); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(calls, []string{"+Root", "+child", "-child", "-Root"}) {
			t.Fatal(calls)
		}
	}
	i.SetFuncHook(nil, nil)
	if _, err := f.Call(); err != x.ErrYield {
		t.Fatal(err)
	}
	if _, err := f.Resume(); err != nil || len(calls) != 4 {
		t.Fatal(calls, err)
	}
}

func TestFrameHookBudgets(t *testing.T) {
	for _, src := range []string{
		`func Sum(n int) int {if n==0{return 0};return n+Sum(n-1)}
         func run() int{return Sum(6)}`,
		`import "iter"
         func run() int {
             next,stop:=iter.Pull(func(y func(int)bool){for i:=1;i<=6;i++{if !y(i){return}}})
             defer stop()
             n:=0
             for {v,ok:=next();if !ok{return n};n+=v}
         }`,
		`func fail(){panic("test")}
         func run()(n int){defer func(){if recover()!=nil {n=21}}();fail();return}`,
	} {
		prog := ixgotest.Compile(t, src, nil)
		trace := func(debug bool, budget int) []string {
			t.Helper()
			i := ixgotest.New(t, prog)
			var calls []string
			if debug {
				i.SetDebug(func(x.DebugInfo) {})
			}
			i.SetFuncHook(func(d x.DebugInfo) { calls = append(calls, "+"+d.Function) }, func(d x.DebugInfo) { calls = append(calls, "-"+d.Function) })
			f := ixgotest.Bind(t, i, "run")
			f.Budget = budget
			v, err := f.Call()
			for err == x.ErrBudget {
				calls = append(calls, "|")
				if len(calls) > 5000 {
					t.Fatal("no progress")
				}
				v, err = f.Resume()
			}
			if err != nil || v.Int() != 21 {
				t.Fatal(v, err)
			}
			return calls
		}
		for _, n := range []int{1, 7, 64, x.DefaultBudget} {
			if got, want := trace(false, n), trace(true, n); !slices.Equal(got, want) {
				t.Fatalf("budget %d: frames %v, instruction trace %v", n, got, want)
			}
		}
	}
}

func TestExecutionTrackerCurrentID(t *testing.T) {
	t.Run("visible", func(t *testing.T) { checkCurrentID(t, nil) })
	t.Run("filtered", func(t *testing.T) { checkCurrentID(t, func(token.Position) bool { return false }) })
}

func checkCurrentID(t *testing.T, filter func(token.Position) bool) {
	tr := x.NewExecutionTracker(func(x.ExecutionPosition) {}, x.ExecutionOptions{Filter: filter})
	defer tr.Close()
	var ids []uint64
	i := trackedProgram(t, tr, `func Root(){ mark();pause();mark() }`, x.Bindings{
		"pause": x.Yield{}, "mark": func() { ids = append(ids, tr.CurrentID()) },
	})
	a, b := ixgotest.Bind(t, i, "Root"), ixgotest.Bind(t, i, "Root")
	for _, f := range []*x.Func{a, b} {
		if _, err := f.Call(); err != x.ErrYield || tr.CurrentID() != 0 {
			t.Fatal(err, tr.CurrentID())
		}
	}
	for _, f := range []*x.Func{a, b} {
		if _, err := f.Resume(); err != nil || tr.CurrentID() != 0 {
			t.Fatal(err, tr.CurrentID())
		}
	}
	if len(ids) != 4 || ids[0] == 0 || ids[1] == 0 || ids[0] == ids[1] || !slices.Equal(ids[:2], ids[2:]) {
		t.Fatalf("lost task identity: %v", ids)
	}
}

func TestExecutionTrackerNestedWorker(t *testing.T) {
	var ids, clears []uint64
	var depths []int
	active := map[uint64]int{}
	tr := x.NewExecutionTracker(func(e x.ExecutionPosition) {
		if e.Clear {
			delete(active, e.GoroutineID)
			clears = append(clears, e.GoroutineID)
		} else {
			active[e.GoroutineID] = len(e.Stack)
		}
	}, x.ExecutionOptions{TrackStack: true})
	defer tr.Close()
	mark := func() {
		id := tr.CurrentID()
		ids = append(ids, id)
		depths = append(depths, active[id])
	}
	inner := trackedProgram(t, tr, `
		func worker(ch chan int){mark();ch<-42}
		func run()int{mark();ch:=make(chan int);go worker(ch);return <-ch}
	`, x.Bindings{"mark": mark})
	outer := trackedProgram(t, tr, `func run(){mark();enter();mark()}`, x.Bindings{
		"mark": mark,
		"enter": func() {
			if v := ixgotest.Invoke(t, inner, "run"); v.Int() != 42 {
				t.Fatal(v)
			}
		},
	})
	ixgotest.Invoke(t, outer, "run")
	if len(ids) != 4 || ids[0] != ids[1] || ids[0] == ids[2] || ids[0] != ids[3] || !slices.Equal(depths, []int{1, 2, 1, 1}) {
		t.Fatalf("nested task IDs %v, stack depths %v", ids, depths)
	}
	if len(active) != 0 || !slices.Equal(clears, []uint64{ids[2], ids[0]}) {
		t.Fatal(active, clears)
	}
}

func TestExecutionTrackerBlockedTasks(t *testing.T) {
	active := map[uint64]bool{}
	failClear := false
	tr := x.NewExecutionTracker(func(e x.ExecutionPosition) {
		if e.Clear {
			delete(active, e.GoroutineID)
			if failClear {
				failClear = false
				panic("clear")
			}
		} else {
			active[e.GoroutineID] = true
		}
	})
	defer tr.Close()
	i := trackedProgram(t, tr, `
		var ch = make(chan int)
		func worker(){ <-ch }
		func Root(){ go worker(); <-ch }
		func offer() bool { select { case ch<-42: return true; default: return false } }
	`, nil)
	f := ixgotest.Bind(t, i, "Root")
	ids := map[string]uint64{}
	i.SetFuncHookFor([]string{"Root", "worker"}, func(d x.DebugInfo) {
		if ids[d.Function] != 0 {
			t.Fatalf("reentered %s on retry", d.Function)
		}
		ids[d.Function] = tr.CurrentID()
	}, func(d x.DebugInfo) {
		if !active[ids[d.Function]] {
			t.Fatalf("lost %s position before exit", d.Function)
		}
		delete(ids, d.Function)
	})
	if _, err := f.Call(); err != x.ErrWouldBlock || tr.CurrentID() != 0 {
		t.Fatal(err, tr.CurrentID())
	}
	if _, err := f.Resume(); err != x.ErrWouldBlock || tr.CurrentID() != 0 || len(active) != 2 ||
		!active[ids["Root"]] || !active[ids["worker"]] || ids["Root"] == ids["worker"] {
		t.Fatal(err, ids, active)
	}
	if err := f.Cancel(); err != nil || len(active) != 0 || len(ids) != 0 {
		t.Fatal(err, active, ids)
	}
	if ixgotest.Invoke(t, i, "offer").Bool() {
		t.Fatal("cancelled task still waiting")
	}

	// A failing notification for the first task cannot strand the other
	// task's exit hook, tracking position or channel registration.
	if _, err := f.Call(); err != x.ErrWouldBlock || len(active) != 2 {
		t.Fatal(err, active)
	}
	failClear = true
	if got := callbackPanic(func() { f.Cancel() }); got != "clear" {
		t.Fatalf("tracker panic %v", got)
	}
	if _, err := f.Resume(); err != x.ErrIdle || len(active) != 0 || len(ids) != 0 || ixgotest.Invoke(t, i, "offer").Bool() {
		t.Fatal(err, active, ids)
	}
}

func TestExecutionTrackerCallbackHost(t *testing.T) {
	tr := x.NewExecutionTracker(func(x.ExecutionPosition) {}, x.ExecutionOptions{TrackStack: true})
	defer tr.Close()
	var ids []uint64
	var child *x.Func
	mark := func() { ids = append(ids, tr.CurrentID()) }
	b := x.Bindings{"mark": mark, "wrap": func(cb func()) { mark(); ixgotest.Call(t, child); cb(); mark() }}
	p, err := (compiler.Options{ExecutionTracker: tr}).CompileFiles(map[string]string{"event.go": `package main
		func wrap(func())
		func child(){mark()}
		func run(){mark();wrap(func(){mark()});mark()}
	`}, b)
	if err != nil {
		t.Fatal(err)
	}
	q, err := (x.LoadOptions{ExecutionTracker: tr}).LoadBytecode(ixgotest.Marshal(t, p), b)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, q} {
		ids = nil
		i := ixgotest.New(t, prog)
		child = ixgotest.Bind(t, i, "child")
		ixgotest.Invoke(t, i, "run")
		if len(ids) != 6 || ids[0] == 0 || len(slices.Compact(slices.Clone(ids))) != 1 || tr.CurrentID() != 0 {
			t.Fatal(ids)
		}
	}
}
