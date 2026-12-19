package upstream

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/goplus/ixgo"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayTrackerUnwind(t *testing.T) {
	srcs := scriptsFor(scanCorpus(t), "execution_test.go", "TestExecutionTrackerUnwindingAndOtherHooks", "main")
	if len(srcs) != 5 {
		t.Fatal(len(srcs))
	}
	for j, src := range srcs {
		for _, repeated := range []bool{false, true} {
			t.Run(fmt.Sprintf("case%d/repeated=%t", j, repeated), func(t *testing.T) {
				ref := ixgo.NewContext(0)
				var timeline []string
				var debug int
				ref.SetDebug(func(*ixgo.DebugInfo) { debug++ })
				ref.SetFuncHook(nil, func(e *ixgo.FuncInfo) { timeline = append(timeline, e.Name()) })
				rt := ixgo.NewExecutionTracker(func(e ixgo.ExecutionPosition) {
					if e.Clear {
						timeline = append(timeline, "clear")
					}
				}, ixgo.ExecutionOptions{ReportRepeated: repeated})
				defer rt.Close()
				ref.SetExecutionTracker(rt)
				code, err := ref.RunFile("main.go", src, nil)
				checkExit := func() {
					t.Helper()
					if debug == 0 || len(timeline) < 2 || !slices.Equal(timeline[len(timeline)-2:], []string{"main", "clear"}) {
						t.Fatal(timeline, debug)
					}
				}
				checkExit()
				for _, budget := range []int{limit, 1} {
					timeline = nil
					debug = 0
					var stack []string
					tr := x.NewExecutionTracker(func(e x.ExecutionPosition) {
						if e.Clear {
							timeline = append(timeline, "clear")
						}
					}, x.ExecutionOptions{ReportRepeated: repeated})
					defer tr.Close()
					i := trackedInstance(t, src, nil, tr)
					i.SetDebug(func(x.DebugInfo) { debug++ })
					i.SetFuncHook(func(d x.DebugInfo) { stack = append(stack, d.Function) }, func(d x.DebugInfo) {
						if len(stack) == 0 || stack[len(stack)-1] != d.Function {
							t.Fatal(stack, d)
						}
						stack = stack[:len(stack)-1]
						timeline = append(timeline, d.Function)
					})
					f, e := i.Bind("main")
					if e != nil {
						t.Fatal(e)
					}
					_, e = invoke(f, budget)
					exitCode := 0
					var exit *x.ExitError
					if errors.As(e, &exit) {
						exitCode, e = exit.Code, nil
					}
					if (err != nil) != (e != nil) || err == nil && code != exitCode {
						t.Fatalf("got %d %v want %d %v", exitCode, e, code, err)
					}
					checkExit()
					if len(stack) != 0 {
						t.Fatal(stack)
					}
				}
			})
		}
	}
}

func TestReplayTrackerGoexit(t *testing.T) {
	src := mainScript(t, scanCorpus(t), "execution_test.go", "TestExecutionTrackerGoexitInHostGoroutine").Source
	for _, budget := range []int{1, limit} {
		var lines []int
		tr := x.NewExecutionTracker(func(e x.ExecutionPosition) { lines = append(lines, e.Position.Line) })
		var cleaned int
		f := trackedFunction(t, src, "Worker", x.Bindings{"Finished": func(n int) { cleaned = n }}, tr)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, err := invoke(f, budget, x.Int(42))
			if err != x.ErrGoexitDeadlock {
				t.Error(err)
			}
		}()
		awaitTrace(t, done)
		if cleaned != 42 || !slices.Contains(lines, 4) || lines[len(lines)-1] != 0 {
			t.Fatal(cleaned, lines)
		}
		tr.Close()
	}
}
