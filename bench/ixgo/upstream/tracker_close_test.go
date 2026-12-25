package upstream

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	x "github.com/joeykchen/ixgo2/runtime"
)

func awaitTrace[T any](t *testing.T, c <-chan T) T {
	t.Helper()
	select {
	case val := <-c:
		return val
	case <-time.After(8 * time.Second):
		t.Fatal("timed out waiting for tracker")
	}
	panic("unreachable")
}

func traceGate(t *testing.T) (<-chan struct{}, func()) {
	c := make(chan struct{})
	release := sync.OnceFunc(func() { close(c) })
	t.Cleanup(release)
	return c, release
}

func closeAsync(tr *x.ExecutionTracker) <-chan struct{} {
	done := make(chan struct{})
	go func() { defer close(done); tr.Close() }()
	return done
}

func TestReplayTrackerInFlight(t *testing.T) {
	src := mainScript(t, scanCorpus(t), "execution_test.go", "executionTestSource").Source
	for _, repeated := range []bool{true, false} {
		for _, clear := range []bool{true, false} {
			t.Run(fmt.Sprintf("repeated=%t/clear=%t", repeated, clear), func(t *testing.T) {
				pending := make(chan x.ExecutionPosition, 1)
				release, unblock := traceGate(t)
				var held atomic.Bool
				var events []x.ExecutionPosition
				tr := x.NewExecutionTracker(func(e x.ExecutionPosition) {
					if e.Clear == clear && held.CompareAndSwap(false, true) {
						pending <- e
						<-release
						return
					}
					events = append(events, e)
				}, x.ExecutionOptions{ReportRepeated: repeated})
				f := trackedFunction(t, src, "Root", nil, tr)
				done := make(chan error, 1)
				go func() { _, err := invoke(f, 1, x.Int(1)); done <- err }()
				old := awaitTrace(t, pending)
				n := len(events)
				awaitTrace(t, closeAsync(tr))
				if len(events) != n+1 || !events[n].Clear || events[n].Sequence <= old.Sequence || events[n].GoroutineID != old.GoroutineID {
					t.Fatal(events, old)
				}
				unblock()
				if err := awaitTrace(t, done); err != nil || len(events) != n+1 {
					t.Fatal(events, err)
				}
			})
		}
	}
}

func TestReplayTrackerConcurrentClose(t *testing.T) {
	src := mainScript(t, scanCorpus(t), "execution_test.go", "TestExecutionTrackerCloseMultipleGoroutines").Source
	for _, repeated := range []bool{true, false} {
		t.Run(fmt.Sprintf("repeated=%t", repeated), func(t *testing.T) {
			const workers = 3
			ready := make(chan struct{}, workers)
			clearing := make(chan struct{})
			release, resume := traceGate(t)
			finish, unblock := traceGate(t)
			var tr *x.ExecutionTracker
			var events []x.ExecutionPosition
			var mu sync.Mutex
			var first sync.Once
			tr = x.NewExecutionTracker(func(e x.ExecutionPosition) {
				mu.Lock()
				events = append(events, e)
				mu.Unlock()
				if e.Clear {
					tr.Close()
					first.Do(func() { close(clearing); <-finish })
				}
			}, x.ExecutionOptions{ReportRepeated: repeated})
			p := trackedProgram(t, src, x.Bindings{"Hold": func(n int) {
				if n < workers {
					ready <- struct{}{}
					<-release
				}
			}}, tr)
			done := make(chan error, workers)
			// Instances are serial. Only the program and its tracker are shared.
			var last *x.Func
			for j := range workers {
				i, err := p.New()
				if err != nil {
					t.Fatal(err)
				}
				f, err := i.Bind("Worker")
				last = f
				if err != nil {
					t.Fatal(err)
				}
				go func() {
					v, err := invoke(f, 1, x.Int(j))
					if err == nil && v.Int() != j+1 {
						err = fmt.Errorf("worker %d returned %v", j, v)
					}
					done <- err
				}()
			}
			for range workers {
				select {
				case <-ready:
				case err := <-done:
					t.Fatalf("worker returned before Hold: %v", err)
				case <-time.After(8 * time.Second):
					t.Fatal("timed out waiting for Hold")
				}
			}
			n := len(events)
			visible := map[uint64]bool{}
			var seq uint64
			for _, e := range events {
				if e.Clear || e.Position.Line != 4 || e.GoroutineID == 0 {
					t.Fatal(e)
				}
				visible[e.GoroutineID] = true
				seq = max(seq, e.Sequence)
			}
			if len(visible) != workers {
				t.Fatal(events)
			}
			// Close publishes one clear per task. While its first callback is
			// blocked, neither another Close nor a returning task may wait on it.
			closed := closeAsync(tr)
			awaitTrace(t, clearing)
			again := closeAsync(tr)
			resume()
			awaitTrace(t, again)
			for range workers {
				if err := awaitTrace(t, done); err != nil {
					t.Fatal(err)
				}
			}
			if len(events) != n+1 {
				t.Fatal(events)
			}
			unblock()
			awaitTrace(t, closed)
			if v, err := invoke(last, 1, x.Int(workers)); err != nil || v.Int() != workers+1 {
				t.Fatal(v, err)
			}
			if len(events) != n+workers {
				t.Fatal(events)
			}
			for _, e := range events[n:] {
				if !e.Clear || e.Position.IsValid() || !visible[e.GoroutineID] || e.Sequence <= seq {
					t.Fatal(e)
				}
				delete(visible, e.GoroutineID)
				seq = e.Sequence
			}
		})
	}
}
