package engine_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
)

func TestCleanupDuringAtomicAdd(t *testing.T) {
	p := ixgotest.Compile(t, `import "sync/atomic"
	var G int64
	func cleanup() { atomic.AddInt64(&G, 2) }
	func add() { atomic.AddInt64(&G, 1) }
	func worker() {
		done := make(chan bool)
		go func() { add(); done <- true }()
		<-done
	}`, nil)

	for mode, p := range map[string]*engine.Program{"source": p, "image": ixgotest.RoundTrip(t, p)} {
		for _, name := range []string{"add", "worker"} {
			t.Run(mode+"/"+name, func(t *testing.T) { checkCleanup(t, p, name) })
		}
	}
}

// Interrupt at every instruction boundary without relying on GC timing
// or on the exact instructions used to implement AddInt64.
func checkCleanup(t *testing.T, p *engine.Program, name string) {
	for budget := 1; ; budget++ {
		i := ixgotest.New(t, p)
		f := ixgotest.Bind(t, i, name)
		f.Budget = budget
		_, err := f.Call()
		if err == nil {
			return
		}
		if err != engine.ErrBudget {
			t.Fatal(err)
		}
		engine.QueueCleanup(ixgotest.Bind(t, i, "cleanup"))
		f.Budget = engine.DefaultBudget
		if _, err := f.Resume(); err != nil {
			t.Fatal(err)
		}
		if g, _ := i.Global("G"); g.Int64() != 3 {
			t.Errorf("budget %d: G = %d, want 3", budget, g.Int64())
		}
	}
}

// A string forces tagged registers, whose cached windows are flushed at
// batch boundaries.
func taggedSum(t testing.TB) *engine.Func {
	t.Helper()
	p := ixgotest.Compile(t, `func sum(n int, s string) int {
		if n == 0 { return len(s) }
		return n + sum(n-1, s)
	}`, nil)
	return ixgotest.Func(t, p, "sum")
}

func TestCancelReusesRegisterCapacity(t *testing.T) {
	f := taggedSum(t)
	s := engine.State(f)
	const depth = 256
	n, text := engine.Int(depth), engine.String("x")
	entry := len(s.Regs)
	// Suspend while several frames still hold string arguments.
	f.Budget = 100
	if _, err := f.Call(n, text); err != engine.ErrBudget || len(s.Regs) <= entry {
		t.Fatal(err, len(s.Regs))
	}
	window := s.Regs
	if err := f.Cancel(); err != nil {
		t.Fatal(err)
	}
	if len(s.Regs) < entry || len(s.Regs) >= len(window) || cap(s.Regs) != cap(window) {
		t.Fatalf("entry=%d window=%d/%d", entry, len(s.Regs), cap(s.Regs))
	}
	for j, v := range window {
		if v != (engine.Slot{}) {
			t.Fatalf("register %d survived cancellation", j)
		}
	}
	f.Budget = engine.DefaultBudget
	if got := ixgotest.Call(t, f, n, text).Int(); got != depth*(depth+1)/2+1 {
		t.Fatal(got)
	}
}

func BenchmarkShallowCancelAfterRecursion(b *testing.B) {
	f := taggedSum(b)
	text := engine.String("x")
	ixgotest.Call(b, f, engine.Int(4096), text)
	f.Budget = 1
	b.ReportAllocs()
	for b.Loop() {
		if _, err := f.Call(engine.Int(1), text); err != engine.ErrBudget {
			b.Fatal(err)
		}
		if err := f.Cancel(); err != nil {
			b.Fatal(err)
		}
	}
}

// Single stepping magnifies any full-stack scan.
func BenchmarkDeepResume(b *testing.B) {
	f := taggedSum(b)
	const depth = 1024
	n, s := engine.Int(depth), engine.String("x")
	ixgotest.Call(b, f, n, s)
	f.Budget = 1
	b.ReportAllocs()
	for b.Loop() {
		v, err := f.Call(n, s)
		for err == engine.ErrBudget {
			v, err = f.Resume()
		}
		if err != nil || v.Int() != depth*(depth+1)/2+1 {
			b.Fatal(v, err)
		}
	}
}
