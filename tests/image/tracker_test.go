package image_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// An image keeps source positions, never the original tracker. Loading a
// cached recursive program with a tracker must expose every invocation.
func TestImageTracker(t *testing.T) {
	const src = `package main
 func fib(n int)int{
  if n<2{return n}
  return fib(n-1)+fib(n-2)
 }
 `
	files := map[string]string{"fib.go": src}
	watch := func(lines *[]int) *x.ExecutionTracker {
		tracker := x.NewExecutionTracker(func(e x.ExecutionPosition) {
			if !e.Clear {
				*lines = append(*lines, e.Position.Line)
			}
		}, x.ExecutionOptions{TrackStack: true, ReportRepeated: true})
		t.Cleanup(tracker.Close)
		return tracker
	}
	run := func(p *x.Program) {
		t.Helper()
		if v := ixgotest.Run(t, p, "fib", x.Int(8)); v.Int() != 21 {
			t.Fatal(v)
		}
	}

	var before []int
	tracked, err := (compiler.Options{ExecutionTracker: watch(&before)}).CompileFiles(files, nil)
	if err != nil {
		t.Fatal(err)
	}
	run(tracked)
	want := slices.Clone(before)
	if len(want) < 67 {
		t.Fatal(len(want))
	}
	check := func(p *x.Program) {
		t.Helper()
		var after []int
		data := ixgotest.Marshal(t, p)
		q, err := (x.LoadOptions{ExecutionTracker: watch(&after)}).LoadBytecode(data, nil)
		if err != nil {
			t.Fatal(err)
		}
		run(q)
		run(ixgotest.RoundTrip(t, q))
		if !slices.Equal(want, before) || !slices.Equal(want, after) {
			t.Fatal(len(want), len(before), len(after))
		}
	}
	check(tracked)
	cached, err := (compiler.Options{Memoize: true}).CompileFiles(files, nil)
	if err != nil {
		if strings.Contains(err.Error(), "ixgo2_nomemo") {
			return
		}
		t.Fatal(err)
	}
	check(cached)
}
