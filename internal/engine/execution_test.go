package engine

import "testing"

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
	buf := sharedArray[int]{1, 2}
	cell := &scalarBuffer[int]{17}
	root := &Slot{X: Fields{{X: Fields{viewSlot(buf), viewSlot(cell)}}}}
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

// Exercise both directions of the view boundary through an enclosing record.
// Loading freezes the old elements. Writing updates the existing backing
// storage, including when the parent is assigned as a whole.
func TestNestedStorageViews(t *testing.T) {
	type payload struct{ n int }
	value := &payload{17}
	data := sharedArray[int]{1, 2}
	word := &scalarBuffer[int]{3}
	live := Fields{viewSlot(data), viewSlot(word), {X: value}}
	saved := live.clone()
	storeStorage(&Slot{X: live}, Slot{X: Fields{{X: []int{4, 5}}, {I: 6}, {X: nil}}})
	if data[0] != 4 || data[1] != 5 || word[0] != 6 || live[2].X != nil {
		t.Fatal("store detached live storage", live)
	}
	if saved[0].X.([]int)[0] != 1 || saved[1].I != 3 || saved[2].X != value {
		t.Fatal("stored through snapshot", saved)
	}
	for _, v := range saved {
		if v.Kind == viewKind {
			t.Fatal("view escaped into value", v)
		}
	}
	loadStorage(&saved[0], &live[0])
	data[0] = 7
	if readStorage(saved[0]).X.([]int)[0] != 4 || readStorage(live[0]).X.([]int)[0] != 7 {
		t.Fatal("expected an independent snapshot")
	}
}
