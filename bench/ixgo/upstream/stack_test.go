package upstream

import (
	"go/token"
	"sync"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

type stackPositions map[uint64][]token.Position

// Called while all workers are suspended or have returned.
func (active stackPositions) check(t *testing.T, count, depth int) []token.Position {
	t.Helper()
	if len(active) != count {
		t.Fatalf("want %d active calls, got %v", count, active)
	}
	var snapshot []token.Position
	for id, stack := range active {
		if id == 0 || len(stack) != depth {
			t.Fatal(id, stack)
		}
		for _, p := range stack {
			if p.Filename != "main.go" || p.Line != 2 {
				t.Fatal(stack)
			}
		}
		snapshot = stack
	}
	return snapshot
}

// Suspend in a separate callback file. The script frames below it retain
// their original positions, even across simultaneous calls to the same code.
func stackProbe(t *testing.T, test, name string, active stackPositions) (func() *ixgo2.Func, ixgo2.Value) {
	t.Helper()
	src := scriptsFor(scanCorpus(t), "execution_test.go", test, "main")
	if len(src) != 1 {
		t.Fatalf("%s: want one source, got %d", test, len(src))
	}
	var mu sync.Mutex
	tr := ixgo2.NewExecutionTracker(func(e ixgo2.ExecutionPosition) {
		mu.Lock()
		defer mu.Unlock()
		if e.Clear {
			delete(active, e.GoroutineID)
		} else {
			active[e.GoroutineID] = e.Stack
		}
	}, ixgo2.ExecutionOptions{TrackStack: true, Filter: func(p token.Position) bool { return p.Filename == "main.go" }})
	t.Cleanup(tr.Close)
	p, err := (compiler.Options{ExecutionTracker: tr}).CompileFiles(map[string]string{"main.go": src[0], "probe.go": `package main
        func Wait(int){ Pause() }
        func Callback()func(int){return Wait}
        `}, ixgo2.Bindings{"Pause": ixgo2.Yield{}})
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	bind := func(name string) *ixgo2.Func {
		t.Helper()
		f, err := i.Bind(name)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	cb, err := bind("Callback").Call()
	if err != nil {
		t.Fatal(err)
	}
	return func() *ixgo2.Func { return bind(name) }, cb
}

func checkFrames(t *testing.T, f *ixgo2.Func, name string, depth int) []ixgo2.DebugInfo {
	t.Helper()
	stack := f.Stack()
	if len(stack) != depth+1 || stack[0].Function != "Wait" {
		t.Fatalf("want callback over %d %s frames, got %v", depth, name, stack)
	}
	for _, fr := range stack[1:] {
		if fr.Function != name || fr.Position.Filename != "main.go" || fr.Position.Line != 2 {
			t.Fatal(fr)
		}
	}
	return stack[1:]
}

func TestReplayStackSnapshots(t *testing.T) {
	t.Run("Worker", func(t *testing.T) {
		active := make(stackPositions)
		bind, cb := stackProbe(t, "TestExecutionTrackerGoroutinesOnSameLine", "Worker", active)
		workers := []*ixgo2.Func{bind(), bind()}
		var wg sync.WaitGroup
		for id, f := range workers {
			wg.Go(func() {
				if _, err := f.Call(ixgo2.Int(id), cb); err != ixgo2.ErrYield {
					t.Errorf("worker %d: %v", id, err)
				}
			})
		}
		wg.Wait()
		for j, f := range workers {
			// Both are suspended initially. Completing one cannot clear the other.
			active.check(t, len(workers)-j, 1)
			for _, worker := range workers[j:] {
				checkFrames(t, worker, "Worker", 1)
			}
			if _, err := f.Resume(); err != nil || len(f.Stack()) != 0 {
				t.Fatal(err, f.Stack())
			}
		}
		active.check(t, 0, 0)
	})
	t.Run("Root", func(t *testing.T) {
		active := make(stackPositions)
		bind, cb := stackProbe(t, "TestExecutionStackSameLineRecursion", "Root", active)
		var saved []token.Position
		f := bind()
		var first []ixgo2.DebugInfo
		for range 2 {
			_, err := f.Call(ixgo2.Int(3), cb)
			for n := 3; n >= 0; n-- {
				if err != ixgo2.ErrYield {
					t.Fatal(err)
				}
				stack := checkFrames(t, f, "Root", 4-n)
				trace := active.check(t, 1, len(stack))
				if first == nil {
					first, saved = stack, trace
				}
				_, err = f.Resume()
			}
			if err != nil || len(f.Stack()) != 0 {
				t.Fatal(err, f.Stack())
			}
		}
		active.check(t, 0, 0)
		if len(saved) != 1 || saved[0].Line != 2 || len(first) != 1 || first[0].Function != "Root" || first[0].Position.Line != 2 {
			t.Fatal(first, saved)
		}
	})
}
