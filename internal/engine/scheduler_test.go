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
