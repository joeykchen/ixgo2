package engine

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestIdleCallbackStorage(t *testing.T) {
	for _, scalar := range []bool{false, true} {
		i := new(Instance)
		i.config.MaxCallFrames = 3
		entry := func(n int) *Closure {
			fn := new(Function)
			fn.Scalar = scalar
			fn.Size = 1
			fn.Literals = []Literal{{Val: vm.Integer(n)}}
			return &Closure{Fn: fn}
		}
		old := entry(1)
		f := i.takeCallback(old.Fn, old)
		f.state.Frames[:1][0].env = old
		if !scalar {
			f.state.Regs[0].X = old
		}
		i.putCallback(f)
		s := &f.state
		// Private wrappers can own arbitrary Go captures through their entry.
		if s.Instance != nil || s.Entry != nil || s.env != nil || s.Frames[:1][0].env != nil || !scalar && s.Regs[0].X != nil {
			t.Fatal("idle stack retained a closure or its entry")
		}
		next := entry(42)
		if i.takeCallback(next.Fn, next) != f || s.Instance != i || s.Entry != next.Fn || s.env != next {
			t.Fatal("failed to rebind idle storage")
		}
		i.putCallback(f)
		if i.takeCallback(next.Fn, nil) != f || s.env != nil {
			t.Fatal("class method retained a callback environment")
		}
		if i.takeCallback(next.Fn, next) == f {
			t.Fatal("reentry reused the active handle")
		}
		f.pushEntry()
		if s.framesLeft() != 2 {
			t.Fatalf("reused callback has %d frames left, want 2", s.framesLeft())
		}
		if scalar && s.Words[0].Int() != 42 || !scalar && s.Regs[0].I != 42 {
			t.Fatal("stale callback literal")
		}
	}
}

func TestDiscardWorkerCallbackCount(t *testing.T) {
	var root, worker Func
	worker.state.Instance = new(Instance)
	group := &taskGroup{root: &root, workersOnly: true}
	group.queue.Add(&worker)
	root.state.group, worker.state.group = group, group
	calls := 0
	session := &callbackSession{stop: func() { calls++ }}
	worker.state.Frames = []Frame{{host: session}}
	worker.countHost(session, 1)
	root.discard()
	if calls != 1 || root.inCallback() || worker.state.parkedHosts != 0 {
		t.Fatalf("stops=%d callbacks=%d parked=%d", calls, root.state.callbacks, worker.state.parkedHosts)
	}
}
