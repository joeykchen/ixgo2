package storage

import (
	"runtime"
	"testing"
)

func TestWeakRecordView(t *testing.T) {
	a := []Slot{{X: Fields{{I: 1}}}, {X: Fields{{I: 2}}}}
	p := ArrayOf[Slot]().Weaken(a[:1])
	view := p.Resolve(true).(*Slot)
	if _, owner := view.X.(ElementOwner); owner || OwnedBacking(view.X) != nil {
		t.Fatal("restored view owns the borrowed storage")
	}
	var dst Slot
	if n := testing.AllocsPerRun(10, func() { FastElements(&dst, view, true) }); n != 0 {
		t.Fatal("accessing a record view allocated", n)
	}
	records, ok := dst.X.([]Slot)
	if !ok || len(records) != 1 || cap(records) != 1 || &records[0] != &a[0] {
		t.Fatal("weak reference changed array extent or identity")
	}
	snapshot := Read(*view)
	records[0].X.(Fields)[0].I++
	if snapshot.X.([]Slot)[0].X.(Fields)[0].I != 1 {
		t.Fatal("value shares record fields with the restored view")
	}
	runtime.KeepAlive(a)
}

func TestInternPool(t *testing.T) {
	pool := NewInternPool(func(s Slot) any { return s.X.(*Slot).I }, Weaken[Slot])
	first, second := &Slot{I: 1}, &Slot{I: 1}
	intern := func(typ int, ptr *Slot) any {
		return pool.Intern(typ, ptr.I, func() Slot { return Slot{X: ptr} }).X
	}
	if intern(1, first) != first || intern(2, second) != second {
		t.Fatal("distinct types shared a slot")
	}
	pool.sweep()
	if intern(1, second) != first || intern(2, first) != second {
		t.Fatal("sweep lost a live slot")
	}
	first.I = 2
	if intern(1, second) != second {
		t.Fatal("replaced cell used stale key")
	}
	first.I = 1
	if intern(1, first) != second {
		t.Fatal("copy superseded the current owner")
	}
	runtime.KeepAlive(first)
	runtime.KeepAlive(second)
}

func TestInternRebind(t *testing.T) {
	p := NewInternPool(func(s Slot) any { return s.X.(*Slot).I }, Weaken[Slot])
	v := new(Slot)
	for range 256 {
		v.I = 0
		p.Intern(1, 1, func() Slot { v.I = 1; return Slot{X: v} })
	}
	for _, refs := range p.slots {
		if len(refs) != 1 {
			t.Fatalf("retained %d entries for one wrapper", len(refs))
		}
	}
	runtime.KeepAlive(v)
}
