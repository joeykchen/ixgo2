package upstream

import (
	"fmt"
	"sync"
	"testing"

	"github.com/goplus/ixgo"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

const sessionTest = "TestExecutionTrackerRunMainKeepsSessionOpen"

// Keep one worker blocked while the host calls the saved function, first
// with tracking enabled and then after the shared session closes.
type mainSession struct {
	ready, release, finished chan struct{}
	unblock                  func()
	saved                    func(int) int
	awaited, savedBeforeHold bool
}

func (s *mainSession) reset() {
	*s = mainSession{ready: make(chan struct{}), release: make(chan struct{}), finished: make(chan struct{})}
	s.unblock = sync.OnceFunc(func() { close(s.release) })
}

func (s *mainSession) save(cb func(int) int) { s.saved = cb }
func (s *mainSession) hold() <-chan struct{} {
	s.savedBeforeHold = s.saved != nil
	close(s.ready)
	return s.release
}

func (s *mainSession) await() <-chan struct{} { s.awaited = true; return s.ready }
func (s *mainSession) finish()                { close(s.finished) }
func (s *mainSession) bind(h ixgo2.Bindings) {
	h["Save"], h["Finished"] = s.save, s.finish
	h["Hold"], h["Await"] = ixgo2.Await(s.hold), ixgo2.Await(s.await)
}

func sessionFailure(reason any) outcome {
	return outcome{Stage: "fixture", Failure: fmt.Sprint(reason)}
}

func closedSignal(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func (s *mainSession) afterMain(stop func(), drain func() error) outcome {
	if !s.awaited || !closedSignal(s.ready) || !s.savedBeforeHold || closedSignal(s.finished) {
		return sessionFailure("main returned without a saved callback and a held worker")
	}
	a := s.saved(41)
	if stop != nil {
		stop()
	}
	b := s.saved(42)
	if early := closedSignal(s.finished); a != 42 || b != 43 || early {
		return sessionFailure(fmt.Sprintf("callbacks %d and %d, early finish %v", a, b, early))
	}
	s.unblock()
	if err := drain(); err != nil {
		return sessionFailure(err)
	}
	if !closedSignal(s.finished) {
		return sessionFailure("missing deferred Finished")
	}
	return outcome{Values: []string{typedValue(a, 1), typedValue(b, 1)}}
}

func (s *mainSession) candidate(f *ixgo2.Func, budget int) outcome {
	s.reset()
	f.KeepWorkers = true
	defer f.Cancel()
	if _, err := invoke(f, budget); err != nil {
		return sessionFailure(err)
	}
	if !f.WorkersPending() {
		return sessionFailure("worker lost after main")
	}
	return s.afterMain(nil, drainWorker(f))
}
func drainWorker(f *ixgo2.Func) func() error {
	return func() error {
		v, err := f.Resume()
		_, err = finishCall(nil, f, v, err)
		if err == nil && f.WorkersPending() {
			return fmt.Errorf("worker still pending after release")
		}
		return err
	}
}

func referenceSession(ctx *ixgo.Context, src string) outcome {
	var s mainSession
	s.reset()
	defer s.unblock()
	wait := func(ch <-chan struct{}) {
		select {
		case <-ch:
		case <-ctx.RunContext.Done():
		}
	}
	tracker := ixgo.NewExecutionTracker(func(ixgo.ExecutionPosition) {})
	stop := sync.OnceFunc(tracker.Close)
	defer stop()
	ctx.SetExecutionTracker(tracker)
	ctx.RegisterExternal("main.Save", s.save)
	ctx.RegisterExternal("main.Finished", s.finish)
	ctx.RegisterExternal("main.Hold", func() { wait(s.hold()) })
	ctx.RegisterExternal("main.Await", func() { wait(s.await()) })
	i, err := ctx.LoadInterp("execution.go", src)
	if err != nil {
		return sessionFailure(err)
	}
	if err = i.RunInit(); err != nil {
		return sessionFailure(err)
	}
	if code, err := i.RunMain(); code != 0 || err != nil {
		return sessionFailure(fmt.Sprintf("RunMain %d %v", code, err))
	}
	return s.afterMain(stop, func() error {
		wait(s.finished)
		return ctx.RunContext.Err()
	})
}

func TestReplayOpenSession(t *testing.T) {
	report := scanCorpus(t)
	for _, s := range report.Scripts {
		if s.Test == sessionTest && s.Path == "execution_test.go" {
			got := replay(s, report)
			if got.Status != "match" || len(got.Calls) != 1 ||
				got.Calls[0].Name != "main" || len(got.Calls[0].Fast.Values) != 2 {
				t.Fatalf("%+v", got)
			}
			t.Logf("%+v", got)
			return
		}
	}
	t.Fatal("missing RunMain session test")
}

func TestReplayTrackerSession(t *testing.T) {
	src := mainScript(t, scanCorpus(t), "execution_test.go", sessionTest).Source
	for _, budget := range []int{1, limit} {
		var s mainSession
		s.reset()
		h := ixgo2.Bindings{}
		s.bind(h)
		active := map[uint64]int{}
		var events []ixgo2.ExecutionPosition
		tr := ixgo2.NewExecutionTracker(func(e ixgo2.ExecutionPosition) {
			events = append(events, e)
			if e.Clear {
				delete(active, e.GoroutineID)
			} else {
				active[e.GoroutineID] = e.Position.Line
			}
		})
		f := trackedFunction(t, src, "main", h, tr)
		f.KeepWorkers = true
		if _, err := invoke(f, budget); err != nil || !f.WorkersPending() {
			t.Fatal(err)
		}
		n := len(events)
		if len(active) != 1 {
			t.Fatal(events)
		}
		for worker, line := range active {
			if line != 6 {
				t.Fatal(events)
			}
			stop := func() {
				if len(events) != n+2 || events[n].Position.Line != 7 || !events[n+1].Clear || active[worker] != 6 || len(active) != 1 {
					t.Fatal(events)
				}
				tr.Close()
			}
			got := s.afterMain(stop, drainWorker(f))
			if got.Failure != "" || len(active) != 0 || len(events) != n+3 || !events[n+2].Clear || events[n+2].GoroutineID != worker {
				t.Fatal(got, events)
			}
			break
		}
	}
}

func TestReplayTrackerLateCallback(t *testing.T) {
	const test = "TestExecutionTrackerCloseIgnoresLateHostCallback"
	src := mainScript(t, scanCorpus(t), "execution_test.go", test).Source
	var trace callbackTrace
	trace.ready, trace.release = make(chan struct{}), make(chan struct{})
	h := ixgo2.Bindings{}
	trace.bind(test, func(n string, v any) { h[n] = v })
	var lines []int
	tr := ixgo2.NewExecutionTracker(func(e ixgo2.ExecutionPosition) { lines = append(lines, e.Position.Line) })
	f := trackedFunction(t, src, "Root", h, tr)
	done := make(chan error, 1)
	go func() { _, err := invoke(f, 1); done <- err }()
	awaitTrace(t, trace.ready)
	tr.Close()
	tr.Close()
	close(trace.release)
	if err := awaitTrace(t, done); err != nil || len(lines) != 2 || lines[0] != 4 || lines[1] != 0 || len(trace.calls) != 2 || trace.calls[1] != "returned" {
		t.Fatal(err, lines, trace.calls)
	}
}
