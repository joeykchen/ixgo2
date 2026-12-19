package storage

import (
	"runtime"
	"testing"
)

func TestWeakRecordView(t *testing.T) {
	a := []Slot{{X: Fields{{I: 1}}}, {X: Fields{{I: 2}}}}
	p := Weaken[Slot](a[:1])
	view := p.Strong().(*Slot)
	records := view.X.(Records)
	if len(records) != 1 || cap(records) != 1 || &records[0] != &a[0] {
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
	pool := NewInternPool(func(s *Slot) any { return s.I })
	first, second := &Slot{I: 1}, &Slot{I: 1}
	if pool.Insert(1, first) != nil || pool.Insert(2, second) != nil {
		t.Fatal("distinct types shared a slot")
	}
	pool.sweep()
	if pool.Insert(1, second) != first || pool.Insert(2, first) != second {
		t.Fatal("sweep lost a live slot")
	}
	runtime.KeepAlive(first)
	runtime.KeepAlive(second)
}
