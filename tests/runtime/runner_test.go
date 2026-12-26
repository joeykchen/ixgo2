package runtime_test

import (
	"context"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestRunnerReentry(t *testing.T) {
	p := ixgotest.Compile(t, `
var n int
func Step(v int) int {
	n++
	before := n
	pause()
	return before + v
}`, x.Bindings{"pause": x.Yield{}})
	i := ixgotest.New(t, p)
	var step func(...x.Value) (x.Value, error)
	wait := 0
	r := x.Runner{Instance: i, Wait: func(reason error) error {
		if reason != x.ErrYield {
			t.Fatalf("unexpected wait %v", reason)
		}
		wait++
		if wait == 1 {
			if v, err := step(x.Int(40)); err != nil || v.Int() != 42 {
				t.Fatal(v, err)
			}
		}
		return nil
	}}
	if _, err := r.Bind("Unknown"); err == nil {
		t.Fatal("bound missing entry")
	}
	var err error
	step, err = r.Bind("Step")
	if err != nil {
		t.Fatal(err)
	}
	r.Wait = nil
	if _, err := step(); err == nil {
		t.Fatal("accepted missing argument")
	}
	for _, want := range []int{11, 13} {
		if got, err := step(x.Int(10)); err != nil || got.Int() != want {
			t.Fatal(got, err)
		}
	}
	if wait != 3 {
		t.Fatal(wait)
	}
}

func TestRunnerWait(t *testing.T) {
	ready := make(chan struct{})
	starts, stops := 0, 0
	p := ixgotest.Compile(t, `func Step() int { await(); sum:=0; for i:=0;i<10;i++ {sum+=i}; return sum }`, x.Bindings{
		"await": x.Await(func() <-chan struct{} { starts++; return ready }),
	})
	r := x.Runner{Instance: ixgotest.New(t, p), Budget: 4, Wait: func(reason error) error {
		switch reason {
		case x.ErrBudget:
			stops++
			if stops > 100 {
				t.Fatal("no progress")
			}
		case x.ErrWouldBlock:
			close(ready)
		default:
			t.Fatalf("unexpected wait %v", reason)
		}
		return nil
	}}
	step, err := r.Bind("Step")
	if err != nil {
		t.Fatal(err)
	}
	if v, err := step(); err != nil || v.Int() != 45 || stops == 0 || starts != 1 {
		t.Fatal(v, err, stops, starts)
	}
}

// Cancel releases the parked host even when the scheduler itself panics.
func TestRunnerCancel(t *testing.T) {
	exits := 0
	p := ixgotest.Compile(t, `func Step(){visit(func(){pause()})}`, x.Bindings{
		"pause": x.Yield{},
		"visit": func(cb func()) { defer func() { exits++ }(); cb() },
	})
	r := x.Runner{Instance: ixgotest.New(t, p)}
	for _, tc := range []struct {
		wait      func(error) error
		wantErr   error
		wantPanic any
	}{
		{nil, x.ErrYield, nil},
		{func(error) error { return context.Canceled }, context.Canceled, nil},
		{func(error) error { panic("stop") }, nil, "stop"},
	} {
		r.Wait = tc.wait
		step, err := r.Bind("Step")
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			before := exits
			var gotErr error
			got := callbackPanic(func() { _, gotErr = step() })
			if got != tc.wantPanic || gotErr != tc.wantErr || exits != before+1 {
				t.Fatal(got, gotErr, exits)
			}
		}
	}
}

func TestRunnerHostPanic(t *testing.T) {
	panicNext := true
	i := ixgotest.New(t, ixgotest.Compile(t, `func Step() int {host();return 42}`, x.Bindings{
		"host": func() {
			if panicNext {
				panicNext = false
				panic("host")
			}
		},
	}))
	r := x.Runner{Instance: i, PropagateHostPanics: true}
	step, err := r.Bind("Step")
	if err != nil {
		t.Fatal(err)
	}
	if v := callbackPanic(func() { step() }); v != "host" {
		t.Fatal(v)
	}
	if v, err := step(); err != nil || v.Int() != 42 {
		t.Fatal(v, err)
	}
}
