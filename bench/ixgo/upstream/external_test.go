package upstream

import (
	"fmt"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Replay the upstream host contracts. Position reporting and tracker close
// events belong to ixgo's debugger and are outside these script probes.
func (f *replayFixture) bindInner(s corpus.Script, report *corpus.Report, hosts ixgo2.Bindings) error {
	// The other script in this test implements Root(41) on its own
	// interpreter. Only the zero-argument Root needs a host.
	if e := entries(s.Source); len(e) != 1 || len(e[0].params) != 0 {
		return nil
	}
	sources := scriptsFor(report, s.Path, s.Test, s.Package)
	if len(sources) != 2 {
		return fmt.Errorf("expected both interpreter scripts")
	}
	for _, src := range sources {
		if src == s.Source {
			continue
		}
		prog, err := compiler.Compile("inner.go", src, nil)
		if err != nil {
			return err
		}
		f.pkg = prog
		f.inner = &innerCalls{source: src}
		hosts["CallInner"] = func() { f.inner.record(f.call("Root", ixgo2.Int(41)).Interface()) }
		return nil
	}
	return fmt.Errorf("missing inner interpreter script")
}

type innerCalls struct {
	source  string
	results []any
}

func (c *innerCalls) record(v any) { c.results = append(c.results, v) }

func (c *innerCalls) reference() {
	inner, err := ixgo.NewContext(ixgo.SupportMultipleInterp).LoadInterp("inner.go", c.source)
	if err != nil {
		panic(err)
	}
	defer inner.UnsafeRelease()
	if err := inner.RunInit(); err != nil {
		panic(err)
	}
	v, err := inner.RunFunc("Root", 41)
	if err != nil {
		panic(err)
	}
	c.record(v)
}

func (c *innerCalls) check(o *outcome) {
	if o.Stage == "" {
		if len(c.results) != 1 || c.results[0] != 42 {
			o.Stage, o.Failure = "fixture", fmt.Sprintf("inner Root(41) results %v", c.results)
		} else {
			o.Values = append(o.Values, "inner Root(41)="+typedValue(c.results[0], 1))
		}
	}
	c.results = nil
}

type workerGate struct {
	mu      sync.Mutex
	held    []int
	release chan struct{}
}

const workerCount = 3

func (g *workerGate) hold(n int) {
	g.mu.Lock()
	g.held = append(g.held, n)
	if len(g.held) == workerCount {
		close(g.release)
	}
	g.mu.Unlock()
	select {
	case <-g.release:
	case <-time.After(3 * time.Second):
		panic("timeout waiting for all workers")
	}
}

// Programs may be shared concurrently, instances require serial access.
// Bind every worker before any can block at the barrier.
func (g *workerGate) candidate(prog *ixgo2.Program, name string, budget int) outcome {
	var workers [workerCount]*ixgo2.Func
	for n := range workers {
		inst, err := prog.NewWithConfig(ixgo2.InstanceConfig{InitBudget: limit})
		if err != nil {
			return outcome{Stage: "init", Failure: err.Error()}
		}
		workers[n], err = inst.Bind(name)
		if err != nil {
			return outcome{Stage: "bind", Failure: err.Error()}
		}
	}
	return g.run(func(n int) (any, error) {
		v, err := invoke(workers[n], budget, ixgo2.Int(n))
		return v.Interface(), err
	})
}

func (g *workerGate) run(fn func(int) (any, error)) outcome {
	g.held = nil
	g.release = make(chan struct{})
	var wg sync.WaitGroup
	var results [workerCount]any
	var errs [workerCount]error
	for n := range workerCount {
		wg.Go(func() { results[n], errs[n] = fn(n) })
	}
	wg.Wait()
	slices.Sort(g.held)
	if !slices.Equal(g.held, []int{0, 1, 2}) {
		return outcome{Stage: "fixture", Failure: fmt.Sprintf("Hold inputs %v", g.held)}
	}
	var o outcome
	for n, v := range results {
		if errs[n] != nil || v != n+1 {
			return outcome{Stage: "fixture", Failure: fmt.Sprintf("Worker(%d) = %v, %v", n, v, errs[n])}
		}
		o.Values = append(o.Values, typedValue(v, 1))
	}
	return o
}

const inspectTest = "TestReplInspectLocalAndImportedSymbols"

func inspectHost(n int) int { return n + 1 }

// Check actual calls into the imported package, including the external
// declaration which would otherwise have no standalone entry to probe.
func (p probe) inspectPackage(ctx *ixgo.Context, src string, f *replayFixture) outcome {
	const path = "example.com/inspect"
	if err := ctx.AddImportFile(path, "inspect.go", src); err != nil {
		return outcome{Stage: "fixture", Failure: err.Error()}
	}
	ctx.RegisterExternal(path+".Host", inspectHost)
	r := ixgo.NewRepl(ctx)
	if _, _, err := r.Eval(`import "example.com/inspect"`); err != nil {
		return outcome{Stage: "fixture", Failure: err.Error()}
	}
	return p.inputs(f, func(args []ixgo2.Value) (any, error) {
		_, values, err := r.Eval(fmt.Sprintf("inspect.%s(%d)", p.name, args[0].Int()))
		if err != nil {
			return nil, err
		}
		if len(values) != 1 || values[0].Type != reflect.TypeFor[int]() {
			return nil, fmt.Errorf("unexpected result %v", values)
		}
		return values[0].Value, nil
	})
}

// Observe the host callbacks. This compares their arguments and order,
// without claiming that the two interpreters emit the same debug events.
type callbackTrace struct {
	calls          []string
	callback       string
	ready, release chan struct{}
}

func (c *callbackTrace) bind(test string, register func(string, any)) {
	switch test {
	case "TestExecutionTrackerGoexitInHostGoroutine":
		register("Finished", func(n int) { c.calls = append(c.calls, fmt.Sprintf("Finished(%d)", n)) })
		return
	case "TestExecutionTrackerRestoresAcrossHostCallback":
		c.callback = "Invoke"
	case "TestExecutionTrackerCloseIgnoresLateHostCallback":
		c.callback = "Block"
	default:
		register("Check", func() { c.calls = append(c.calls, "Check()") })
		return
	}
	register(c.callback, func(cb func()) {
		c.calls = append(c.calls, c.callback)
		if c.ready != nil {
			close(c.ready)
			<-c.release
		}
		cb()
		c.calls = append(c.calls, "returned")
	})

}

func (c *callbackTrace) run(name string, fn func([]ixgo2.Value) (any, error)) outcome {
	var args []ixgo2.Value
	var want []string
	var wantErr error
	switch name {
	case "Worker", "cleanup":
		args = []ixgo2.Value{ixgo2.Int(42)}
		want = []string{"Finished(42)"}
	case "Root", "library":
		want = []string{"Check()"}
		if c.callback != "" {
			want = []string{c.callback, "returned"}
		}
	}
	c.calls = nil
	if c.callback == "Block" && name == "Root" {
		ready, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
		c.ready, c.release = ready, release
		defer close(done)
		go func() {
			select {
			case <-ready:
				close(release)
			case <-done:
			}
		}()
	}
	_, err := fn(args)
	if name == "Worker" {
		wantErr = ixgo2.ErrGoexitDeadlock
	}
	if err != wantErr || !slices.Equal(c.calls, want) {
		return outcome{Stage: "fixture", Failure: fmt.Sprintf("calls=%v, error=%v, want %v, %v", c.calls, err, want, wantErr)}
	}
	return outcome{Values: c.calls}
}

// Worker is called on a separate host goroutine by the upstream test.
// A normal return must not be confused with termination by Goexit.
func runGoexit(i *ixgo.Interp, name string, args []any) error {
	done := make(chan struct{})
	var err error = ixgo2.ErrGoexitDeadlock
	go func() {
		defer close(done)
		defer func() {
			if v := recover(); v != nil {
				err = fmt.Errorf("Worker panic: %v", v)
			}
		}()
		_, err = i.RunFunc(name, args...)
	}()
	<-done
	return err
}
