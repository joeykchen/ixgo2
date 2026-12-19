package upstream

import (
	"fmt"
	"slices"
	"testing"

	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayTrackerOptions(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("accepted multiple options")
		}
	}()
	x.NewExecutionTracker(nil, x.ExecutionOptions{}, x.ExecutionOptions{})
}

func TestReplayTrackerReentry(t *testing.T) {
	report := scanCorpus(t)
	for _, tc := range []struct {
		name                 string
		onClear, closeInside bool
	}{{"Notification", false, false}, {"Clear", true, false}, {"Clear", true, true}} {
		srcs := scriptsFor(report, "execution_test.go", "TestExecutionTrackerReentrant"+tc.name, "main")
		if len(srcs) != 1 {
			t.Fatal(srcs)
		}
		for _, repeated := range []bool{false, true} {
			for _, budget := range []int{limit, 1} {
				t.Run(fmt.Sprintf("%s/close=%t/repeated=%t/budget=%d", tc.name, tc.closeInside, repeated, budget), func(t *testing.T) {
					checkReentry(t, srcs[0], budget, repeated, tc.onClear, tc.closeInside)
				})
			}
		}
	}
}

// Hold an old event until the nested call (or Close) has restored the same
// goroutine at a higher sequence. It must not overwrite the new position.
func checkReentry(t *testing.T, src string, budget int, repeated, onClear, closeInside bool) {
	var tr *x.ExecutionTracker
	var inner *x.Func
	var nested, closing bool
	var latest x.ExecutionPosition
	var lines []int
	var clears int
	tr = x.NewExecutionTracker(func(e x.ExecutionPosition) {
		switch {
		case e.Clear == onClear && !nested:
			nested = true
			if v, err := invoke(inner, budget, x.Int(40)); err != nil || v.Int() != 42 {
				t.Fatal(v, err)
			}
		case e.Clear && closeInside && !closing:
			closing = true
			tr.Close()
		default:
			if e.GoroutineID == 0 || latest.Sequence >= e.Sequence || latest.Sequence != 0 && latest.GoroutineID != e.GoroutineID {
				t.Fatalf("event order %v then %v", latest, e)
			}
			latest = e
			lines = append(lines, e.Position.Line)
			if e.Clear {
				clears++
				if closing {
					tr.Close()
				}
			}
			return
		}
		if latest.Sequence <= e.Sequence || latest.GoroutineID != e.GoroutineID || latest.Clear != e.Clear || latest.Position != e.Position {
			t.Fatalf("superseded %v with %v", e, latest)
		}
	}, x.ExecutionOptions{ReportRepeated: repeated})
	i := trackedInstance(t, src, nil, tr)
	root, err := i.Bind("Root")
	if err != nil {
		t.Fatal(err)
	}
	inner, err = i.Bind("Nested")
	if err != nil {
		t.Fatal(err)
	}
	if v, err := invoke(root, budget, x.Int(41)); err != nil || v.Int() != 42 {
		t.Fatal(v, err)
	}
	n := len(lines)
	tr.Close()
	want := []int{3, 2, 0}
	if onClear {
		want = []int{2, 3, 0}
	}
	if !nested || closing != closeInside || n != len(lines) || clears != 1 || !slices.Equal(slices.Compact(lines), want) {
		t.Fatalf("events %v clears %d", lines, clears)
	}
}
