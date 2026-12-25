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
	pool := NewInternPool(func(s Slot) any { return s.X.(*Slot).I }, Weaken[Slot])
	first, second := &Slot{I: 1}, &Slot{I: 1}
	pool.Add(1, 1, Slot{X: first})
	if pool.Find(2, 1).X != nil {
		t.Fatal("distinct types shared a slot")
	}
	pool.Add(2, 1, Slot{X: second})
	pool.sweep()
	if pool.Find(1, 1).X != first || pool.Find(2, 1).X != second {
		t.Fatal("sweep lost a live slot")
	}
	runtime.KeepAlive(first)
	runtime.KeepAlive(second)
}
