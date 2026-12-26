package runtime_test

import (
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestStackSnapshot(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
        func stop(){pause()}
        func run(){defer stop()}`, x.Bindings{"pause": x.Yield{}}))
	f := ixgotest.Bind(t, i, "run")
	i.SetDebug(func(info x.DebugInfo) {
		stack := f.Stack()
		if len(stack) == 0 || stack[0] != info {
			t.Errorf("got %v, expected %v", stack, info)
		}
	})
	if _, err := f.Call(); err != x.ErrYield {
		t.Fatal(err)
	}
	saved := f.Stack()
	if len(saved) != 2 || saved[0].Function != "stop" || saved[1].Function != "run" {
		t.Fatal(saved)
	}
	if err := f.Cancel(); err != nil || len(f.Stack()) != 0 {
		t.Fatal(err, f.Stack())
	}
	saved[0].Function = "changed"
	if _, err := f.Call(); err != x.ErrYield || f.Stack()[0].Function != "stop" {
		t.Fatal(err, f.Stack())
	}
	if _, err := f.Resume(); err != nil || len(f.Stack()) != 0 {
		t.Fatal(err, f.Stack())
	}
}

func checkStackOverflow(t *testing.T, f *x.Func, args ...x.Value) {
	t.Helper()
	_, err := f.Call(args...)
	if fault, ok := errors.AsType[*x.PanicError](err); !ok || fault.Value != "script stack limit exceeded" {
		t.Fatalf("expected stack limit error, got %v", err)
	}
}

func TestInstanceCallFrames(t *testing.T) {
	p := ixgotest.Compile(t, `import "iter"
		func count(n int) int {
			if n == 0 { return 1 }
			return count(n-1)+1
		}
		func inc(n int) int { return n+1 }
		func project(n int) int {
			if n == 0 { return 1 }
			return inc(n)
		}
		func worker(n int) int {
			c := make(chan int)
			go func(){ c <- count(n) }()
			return <-c
		}
		func pull(n int) int {
			var v int
			next, stop := iter.Pull2(func(func(int, int) bool){ v = count(n) })
			next()
			stop()
			return v
		}`, nil)
	for _, p := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		for _, invalid := range []int{-1, 32769} {
			if _, err := p.Instantiate(x.InstanceConfig{MaxCallFrames: invalid}); err == nil {
				t.Fatalf("accepted %d frames", invalid)
			}
		}
		for _, tc := range []struct {
			name     string
			limit, n int
		}{
			{"count", 0, x.DefaultMaxCallFrames - 1},
			{"count", x.DefaultMaxCallFrames + 1, x.DefaultMaxCallFrames},
			{"project", 1, 0},        // An inlined leaf still consumes a frame.
			{"worker", 8, 6},         // The worker has a separate stack.
			{"worker", 32768, 32766}, // The maximum valid frame limit exceeds a signed 16-bit counter.
			{"pull", 8, 3},           // The producer shares depth with its suspended caller.
		} {
			i, err := p.NewWithConfig(x.InstanceConfig{MaxCallFrames: tc.limit})
			if err != nil {
				t.Fatal(err)
			}
			f := ixgotest.Bind(t, i, tc.name)
			checkStackOverflow(t, f, x.Int(tc.n+1))
			if v, err := f.Call(x.Int(tc.n)); err != nil || v.Int() != tc.n+1 {
				t.Fatalf("%s limit=%d: got %v, %v", tc.name, tc.limit, v, err)
			}
		}
	}
}

// A failed next leaves the producer either unstarted or still at yield.
// The deferred stop must preserve the stack fault and run live defers once.
func TestPullStackLimit(t *testing.T) {
	p := ixgotest.Compile(t, `import "iter"
		var cleaned int
		func finish() { cleaned++ }
		func count() int { return cleaned }
		func deeper(next func()(int, bool)) { next() }
		func run() {
			next, stop := iter.Pull(func(yield func(int) bool) {
				defer finish()
				if yield(1) { yield(2) }
			})
			defer stop()
			next()
			deeper(next)
		}`, nil)
	for _, p := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		for _, tc := range []struct{ limit, cleaned int }{{3, 0}, {8, 1}} {
			i, err := p.NewWithConfig(x.InstanceConfig{MaxCallFrames: tc.limit})
			if err != nil {
				t.Fatal(err)
			}
			checkStackOverflow(t, ixgotest.Bind(t, i, "run"))
			if got := ixgotest.Invoke(t, i, "count").Int(); got != tc.cleaned {
				t.Errorf("limit %d: cleaned %d times, want %d", tc.limit, got, tc.cleaned)
			}
		}
	}
}
