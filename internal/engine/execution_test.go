package engine

import (
	"testing"

	"github.com/goplus/ixgo2/internal/engine/storage"
)

func TestFilteredHooksBeforeProgram(t *testing.T) {
	var instance Instance
	instance.SetFuncHookFor([]string{"run"}, nil, func(DebugInfo) {})
	instance.SetFuncHook(nil, nil)
	if instance.hooks != nil {
		t.Fatal("hooks not cleared")
	}
}

func TestStopCleanupNotification(t *testing.T) {
	q := newFinalizerQueue()
	for id := uint64(1); id <= 3; id++ {
		q.handlers[id] = &Closure{}
	}
	stop := func(id uint64) {
		h := &cleanupHandle{ticket: cleanupTicket{queue: q.handle, id: id}}
		cleanupAdapters["stopCleanup"].Invoke([]Slot{{X: h}}, 0, 0, 0)
	}
	post := func(id uint64) { postCleanup(cleanupTicket{queue: q.handle, id: id}) }

	post(1)
	post(2)
	stop(1)
	if len(q.ready) != 1 || q.ready[0].id != 2 || len(q.wake) != 1 {
		t.Fatal("stopping one cleanup disturbed a pending callback", q.ready)
	}
	stop(2)
	stop(3)
	post(3) // A delayed host callback can still arrive after Stop.
	if len(q.ready) != 0 || len(q.wake) != 0 || len(q.handlers) != 0 {
		t.Fatalf("ready=%d wake=%d handlers=%d", len(q.ready), len(q.wake), len(q.handlers))
	}
}

func TestLoadReferenceViews(t *testing.T) {
	var f Func
	buf := storage.Array[int]{1, 2}
	cell := &storage.Scalar[int]{17}
	root := &Slot{X: Fields{{X: Fields{storage.View(buf), storage.View(cell)}}}}
	ptr := Slot{X: root, I: 1}
	out := Slot{I: 93, Text: "old"}
	f.loadRef(&out, &ptr, 1)
	buf[0] = 9
	if out.I != 0 || out.Text != "" || out.X.([]int)[0] != 1 {
		t.Fatal(out)
	}
	f.loadRef(&out, &ptr, 2)
	if out.I != 17 || out.X != nil {
		t.Fatal(out)
	}
	root.X = Fields{{X: Fields{{I: 4}, {X: &Slot{I: 8}}}}}
	f.loadRef(&out, &ptr, 1)
	if out.I != 4 || out.X != nil {
		t.Fatal(out)
	}
	f.loadRef(&ptr, &ptr, 2)
	if ptr.I != 0 || ptr.X.(*Slot).I != 8 {
		t.Fatal(ptr)
	}
}
