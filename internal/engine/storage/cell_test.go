package storage

import "testing"

// Exercise both directions of the view boundary through an enclosing record.
// Loading freezes the old elements. Writing updates the existing backing
// storage, including when the parent is assigned as a whole.
func TestNestedStorageViews(t *testing.T) {
	type payload struct{ n int }
	value := &payload{17}
	data := Array[int]{1, 2}
	word := &Scalar[int]{3}
	live := Fields{View(data), View(word), {X: value}}
	saved := live.Clone()
	Store(&Slot{X: live}, Slot{X: Fields{{X: []int{4, 5}}, {I: 6}, {X: nil}}})
	if data[0] != 4 || data[1] != 5 || word[0] != 6 || live[2].X != nil {
		t.Fatal("store detached live storage", live)
	}
	if saved[0].X.([]int)[0] != 1 || saved[1].I != 3 || saved[2].X != value {
		t.Fatal("stored through snapshot", saved)
	}
	for _, v := range saved {
		if v.Kind == ViewKind {
			t.Fatal("view escaped into value", v)
		}
	}
	Load(&saved[0], &live[0])
	data[0] = 7
	if Read(saved[0]).X.([]int)[0] != 4 || Read(live[0]).X.([]int)[0] != 7 {
		t.Fatal("expected an independent snapshot")
	}
}

func TestRecordAssignment(t *testing.T) {
	layout := Layout{Zero: Slot{X: Fields{{}}}, Limit: 4}
	a := layout.Make(2, 3)
	all := a[:cap(a)]
	for i := range all {
		all[i].X.(Fields)[0].I = i + 1
	}
	tail := &all[2].X.(Fields)[0]
	if n := CopyRecords(all[1:], a); n != 2 || tail.I != 2 {
		t.Fatalf("overlapping copy changed source before reading it: %v", all)
	}
	a = layout.Append(a, Snapshot(a[:1]))
	if &a[2].X.(Fields)[0] != tail || tail.I != 1 {
		t.Fatal("in-place append detached a field")
	}
	b := layout.Append(a, Snapshot(a[:1]))
	tail.I = 7
	if len(b) != 4 || cap(b) != 4 || b[2].X.(Fields)[0].I != 1 || layout.Zero.X.(Fields)[0].I != 0 {
		t.Fatal("growing append shared mutable storage", b)
	}
}

func TestArrayViews(t *testing.T) {
	for _, src := range [][]int{nil, {}} {
		r := []Slot{{X: src}, {}, {}}
		ConvertArray[int](1, 0, 0, false)(r)
		ConvertArray[int](2, 0, 0, true)(r)
		if r[1].X.([]int) == nil || (r[2].X == nil) != (src == nil) {
			t.Fatalf("zero length conversion of %#v: %+v", src, r)
		}
	}
	base := []int{1, 2}
	dst, cell := Slot{}, Slot{X: base}
	if FastElements(&dst, &cell, true) {
		t.Fatal("mutable view shared immutable data")
	}
	data := BorrowArray[int](&cell).([]int)
	data[0]++
	if !FastElements(&dst, &cell, true) || &dst.X.([]int)[0] != &data[0] || base[0] != 1 {
		t.Fatal("unexpected backing storage", dst, cell)
	}
}

func TestAddressableCells(t *testing.T) {
	flag := []bool{true}
	cell := View(OwnArray(flag))
	addr := Slot{X: &cell}
	var dst Slot
	if !FastElements(&dst, ScriptCell(&addr, 0), true) || &dst.X.([]bool)[0] != &flag[0] {
		t.Fatal("lost addressable bool array")
	}
	addr.I = -1
	if ScriptCell(&addr, 0) != nil {
		t.Fatal("register address resolved as a script cell")
	}
}

type testArrayView struct{ values []int }

func (v testArrayView) LoadSlot() Slot   { return Slot{X: append([]int(nil), v.values...)} }
func (v testArrayView) StoreSlot(s Slot) { copy(v.values, s.X.([]int)) }
func (v testArrayView) Address() any     { return &v.values }
func (v testArrayView) Elements() any    { return v.values }

func TestFastElementsUsesArrayViewContract(t *testing.T) {
	values := []int{1, 2}
	cell := View(testArrayView{values: values})
	var dst Slot
	if !FastElements(&dst, &cell, true) {
		t.Fatal("custom ArrayView was not accepted")
	}
	got := dst.X.([]int)
	got[0] = 7
	if values[0] != 7 {
		t.Fatalf("fast elements detached backing storage: %#v", values)
	}
}

func TestFastElementsKeepsImmutableSourcePath(t *testing.T) {
	source := []int{3, 4}
	cell := Slot{X: source}
	var dst Slot
	if !FastElements(&dst, &cell, false) || &dst.X.([]int)[0] != &source[0] {
		t.Fatal("read-only fast path detached the source")
	}
	if FastElements(&dst, &cell, true) {
		t.Fatal("mutable source bypassed its copy-on-write boundary")
	}
}
