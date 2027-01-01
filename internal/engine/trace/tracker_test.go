package trace

import (
	"go/token"
	"slices"
	"testing"
)

func TestDisabledTracker(t *testing.T) {
	for _, tr := range []*ExecutionTracker{nil, {}, New(nil)} {
		if Enabled(tr) || tr.CurrentID() != 0 {
			t.Fatal("tracking without an observer")
		}
		tr.Close()
	}
}

func TestMultipleOptions(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("accepted multiple options")
		}
	}()
	New(nil, ExecutionOptions{}, ExecutionOptions{})
}

func TestRestoreAcrossFilteredFrames(t *testing.T) {
	var events []ExecutionPosition
	tr := New(func(e ExecutionPosition) { events = append(events, e) }, ExecutionOptions{
		Filter:     func(p token.Position) bool { return p.Filename == "app.go" },
		TrackStack: true,
	})
	a, worker := Attach(tr, nil, true)
	first := token.Position{Filename: "app.go", Line: 1, Column: 2}
	last := token.Position{Filename: "app.go", Line: 1, Column: 9}
	child := token.Position{Filename: "app.go", Line: 2}
	a.Line(1, first)
	a.Line(1, last)
	a.Line(2, token.Position{Filename: "skip.go", Line: 3})
	a.Line(3, child)
	Detach(tr, worker)
	if tr.CurrentID() != 0 {
		t.Fatal("suspended activity is still running")
	}

	a, worker = Attach(tr, a, true)
	a.Restore(2)
	a.Restore(1)
	a.Restore(0)
	Detach(tr, worker)
	tr.Close()
	if len(events) != 4 || events[0].Position != first || !slices.Equal(events[1].Stack, []token.Position{child, last}) ||
		events[2].Position != last || !events[3].Clear {
		t.Fatalf("unexpected positions after resume: %v", events)
	}
	events[1].Stack[0] = token.Position{}
	if !slices.Equal(events[0].Stack, []token.Position{first}) ||
		!slices.Equal(events[2].Stack, []token.Position{last}) || events[3].Stack != nil {
		t.Fatalf("unexpected stack snapshots: %v", events)
	}
}

func TestClearDuringReentry(t *testing.T) {
	// A synchronous call made while delivering a clear can suspend with a
	// newer position. Close must still clear that position.
	var tr *ExecutionTracker
	var events []ExecutionPosition
	tr = New(func(e ExecutionPosition) {
		events = append(events, e)
		if e.Clear && len(events) == 2 {
			nested, worker := Attach(tr, nil, true)
			defer Detach(tr, worker)
			nested.Line(1, token.Position{Line: 2})
		}
	})
	a, worker := Attach(tr, nil, true)
	id := tr.CurrentID()
	a.Line(1, token.Position{Line: 1})
	a.Restore(0)
	tr.Close()
	a.Line(1, token.Position{Line: 3}) // a pending notification after Close
	Detach(tr, worker)
	if id == 0 || len(events) != 4 || !events[3].Clear || Enabled(tr) || tr.CurrentID() != 0 {
		t.Fatalf("unexpected events for task %d: %v", id, events)
	}
	for i, e := range events {
		if e.GoroutineID != id || e.Sequence != uint64(i+1) {
			t.Fatalf("lost task or event order: %v", events)
		}
	}
}
