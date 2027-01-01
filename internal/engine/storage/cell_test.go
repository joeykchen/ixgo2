package storage

import (
	"reflect"
	"testing"
)

// Exercise both directions of the view boundary through an enclosing record.
// Loading freezes the old elements. Writing updates the existing backing
// storage, including when the parent is assigned as a whole.
func TestNestedStorageViews(t *testing.T) {
	type payload struct{ n int }
	value := &payload{17}
	data := []int{1, 2}
	word := &Scalar[int]{3}
	live := Fields{View(array{data, ArrayOf[int]()}), View(word), {X: value}}
	saved := live.Clone()
	Store(&Slot{X: live}, Slot{X: Fields{{X: []int{4, 5}}, {I: 6}, {X: nil}}})
	if data[0] != 4 || data[1] != 5 || word[0] != 6 || live[2].X != nil {
		t.Fatal("store detached live storage", live)
	}
	if saved[0].X.([]int)[0] != 1 || saved[1].I != 3 || saved[2].X != value {
		t.Fatal("stored through snapshot", saved)
	}
	for _, v := range saved {
		if v.Kind() == ViewKind {
			t.Fatal("view escaped into value", v)
		}
	}
	Load(&saved[0], &live[0])
	data[0] = 7
	if Read(saved[0]).X.([]int)[0] != 4 || Read(live[0]).X.([]int)[0] != 7 {
		t.Fatal("expected an independent snapshot")
	}
}

func TestRecordFieldStorage(t *testing.T) {
	empty := NewLayout(Slot{X: Fields{}}, 0).Make(1, 1)
	if fields, ok := empty[0].X.(Fields); !ok || fields != nil {
		t.Fatal("empty record lost its typed nil fields")
	}

	child := Fields{{I: 7}}
	zero := Fields{{X: child}, {}}
	layout := NewLayout(Slot{X: zero}, 3)
	a := layout.Make(0, 3)
	b := layout.Grow(a, 17)
	for _, rows := range [][]Slot{a, b} {
		for i, slot := range rows[:cap(rows)] {
			row := slot.X.(Fields)
			nested := row[0].X.(Fields)
			if cap(row) != len(zero) || row[1].I != 0 || nested[0].I != 7 {
				t.Fatalf("row %d has shared or uninitialized fields", i)
			}
			row[1].I++
			nested[0].I++
		}
	}
	if zero[1].I != 0 || child[0].I != 7 {
		t.Fatal("row modified the zero template")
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
		ArrayOf[int]().Convert(1, 0, 0, false)(r)
		ArrayOf[int]().Convert(2, 0, 0, true)(r)
		if r[1].X.([]int) == nil || (r[2].X == nil) != (src == nil) {
			t.Fatalf("zero length conversion of %#v: %+v", src, r)
		}
	}
	base := []int{1, 2}
	dst, cell := Slot{}, Slot{X: base}
	if FastElements(&dst, &cell, true) {
		t.Fatal("mutable view shared immutable data")
	}
	data := ArrayOf[int]().Borrow(&cell).([]int)
	data[0]++
	if !FastElements(&dst, &cell, true) || &dst.X.([]int)[0] != &data[0] || base[0] != 1 {
		t.Fatal("unexpected backing storage", dst, cell)
	}
}

func TestAddressableCells(t *testing.T) {
	flag := []bool{true}
	cell := View(ArrayOf[bool]().Own(flag))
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

func TestScriptCellAfterReplacement(t *testing.T) {
	first := Fields{{}, {}}
	parent := Fields{{X: first}}
	addr := Slot{X: &Slot{X: parent}, I: 1}
	if ScriptCell(&addr, 0) != &parent[0] || PlainCell(&addr, 2) != &first[1] {
		t.Fatal("wrong parent or nested field")
	}
	next := Fields{{}, View(new(Scalar[int]))}
	parent[0].X = next
	if ScriptCell(&addr, 2) != &next[1] || PlainCell(&addr, 2) != nil {
		t.Fatal("nested field did not follow the replacement view")
	}
}

func TestFastElementsUsesEveryOwnedArrayView(t *testing.T) {
	cases := []struct {
		name string
		view Cell
		data any
	}{
		{"int", ArrayOf[int]().Own([]int{1}), []int{1}},
		{"float", ArrayOf[float64]().Own([]float64{1}), []float64{1}},
		{"bool", ArrayOf[bool]().Own([]bool{true}), []bool{true}},
		{"byte", ArrayOf[byte]().Own([]byte{1}), []byte{1}},
		{"any", ArrayOf[any]().Own([]any{"x"}), []any{"x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := tc.view
			var dst Slot
			if !FastElements(&dst, NewView(view), true) {
				t.Fatal("owned array was not exposed")
			}
			if !reflect.DeepEqual(dst.X, tc.data) {
				t.Fatalf("elements = %v, want %v", dst.X, tc.data)
			}
		})
	}
}

func TestConvertedArrayOwnership(t *testing.T) {
	data := []uint64{11, 22, 33}
	r := []Slot{{X: data}, {}, {}}
	for i, ptr := range []bool{false, true} {
		ArrayOf[uint64]().Convert(uint16(i+1), 0, 2, ptr)(r)
	}
	p := r[2].X.(*Slot)
	view := p.X.(ArrayView)
	if _, owned := view.(ElementOwner); owned || view.Address() != (*[0]uint64)(data) || cap(view.Elements().([]uint64)) != 2 {
		t.Fatal("pointer conversion changed ownership, identity or extent")
	}
	before := Read(*p)
	Store(p, Slot{X: []uint64{44, 55}})
	if data[0] != 44 || data[1] != 55 || data[2] != 33 || r[1].X.([]uint64)[1] != 22 || before.X.([]uint64)[0] != 11 {
		t.Fatal("lost view or snapshot isolation")
	}
	owned := ArrayOf[uint64]().Own(data)
	if owned.At(1) != &data[1] || owned.Address() != view.Address() {
		t.Fatal("lost owned element identity")
	}
}

func TestArrayConversionReplacesDestination(t *testing.T) {
	// Neither a live cell tag nor a field offset belongs to the result.
	field := Slot{X: &Slot{X: Fields{{}}}, I: 1}
	for _, old := range []Slot{View(new(Scalar[int])), field} {
		for _, ptr := range []bool{false, true} {
			r := []Slot{{X: []int{42}}, {X: []Slot{{X: Fields{{I: 42}}}}}, old, old}
			ArrayOf[int]().Convert(2, 0, 1, ptr)(r)
			ArrayOf[Slot]().ConvertRecords(3, 1, 1, ptr)(r)
			for i, got := range r[2:] {
				if got.X == nil || got.Kind() != 0 || got.I != 0 {
					t.Errorf("%T pointer=%t: invalid result %+v", r[i].X, ptr, got)
				}
			}
		}
	}
}

func TestFlatRecordCopies(t *testing.T) {
	layout := NewLayout(Slot{X: Fields{{}, {}}}, 2)
	a := layout.Make(5, 5)
	for i := range a {
		a[i].X.(Fields)[0].I = i + 1
	}
	p := &a[2].X.(Fields)[0]
	layout.AppendSlice(a[:1], a[:4])
	if p.I != 2 || a[4].X.(Fields)[0].I != 4 {
		t.Fatal("append overwrote its input")
	}
	copyLeft := func() { CopyRecords(a, a[1:]) }
	copyLeft()
	if p.I != 3 || a[0].X.(Fields)[0].I != 1 {
		t.Fatal("copy detached fields or read an overwritten row")
	}
	if n := testing.AllocsPerRun(10, copyLeft); n != 0 {
		t.Fatalf("flat copy allocated %g objects", n)
	}
}

func TestRecordCopyWithLiveTail(t *testing.T) {
	layout := NewLayout(Slot{X: Fields{{}}}, 1)
	a := layout.Make(4, 4)
	for i := range a {
		a[i].X.(Fields)[0].I = i + 1
	}
	// The last row discovers a view only after all earlier rows have passed.
	cell := &Scalar[int]{4}
	a[3].X.(Fields)[0] = View(cell)
	CopyRecords(a[1:], a)
	if cell[0] != 3 || a[2].X.(Fields)[0].I != 2 {
		t.Fatal("lost source or live destination", a)
	}
	CopyRecords(a, a[1:])
	cell[0] = 7
	if a[2].X.(Fields)[0].I != 3 {
		t.Fatal("stored a live view instead of its value")
	}
}

func TestRecordCopySharedCells(t *testing.T) {
	// Even distinct row slices can refer to the very same cells.
	// Snapshot both values before a write through either view.
	a, b := new(Scalar[int]), new(Scalar[int])
	row := func(cell *Scalar[int]) Slot { return Slot{X: Fields{View(cell)}} }
	src, dst := []Slot{row(a), row(b)}, []Slot{row(b), row(a)}
	allocs := testing.AllocsPerRun(10, func() {
		a[0], b[0] = 1, 2
		CopyRecords(dst, src)
	})
	if a[0] != 2 || b[0] != 1 || allocs > 1 {
		t.Fatalf("cells %d, %d, snapshot allocated %g objects", a[0], b[0], allocs)
	}
}

func TestRecordCopyReferenceFields(t *testing.T) {
	a := []int{7}
	table := map[int]int{1: 8}
	src := []Slot{{X: Fields{{X: a}, {X: table}, {X: &a[0]}, {X: []int{9}}}}}
	dst := []Slot{{X: make(Fields, 4)}}
	if n := testing.AllocsPerRun(10, func() { CopyRecords(dst, src) }); n != 0 {
		t.Fatal("flat references allocated", n)
	}
	fields := dst[0].X.(Fields)
	fields[0].X.([]int)[0]++
	fields[1].X.(map[int]int)[1]++
	// Mutating a by-value array first takes a private view.
	ArrayOf[int]().Borrow(&fields[3]).([]int)[0]++
	if a[0] != 8 || table[1] != 9 || fields[2].X != &a[0] || src[0].X.(Fields)[3].X.([]int)[0] != 9 {
		t.Fatal("lost shared references or aliased array write")
	}
}

func TestArrayExtent(t *testing.T) {
	layout := ArrayOf[string]()
	data := []string{"a", "b", "tail"}
	convert := layout.Convert(0, 0, 2, true)
	for _, src := range [][]string{data[:2:2], data[:2], data} {
		r := []Slot{{X: src}}
		convert(r)
		v := r[0].X.(*Slot).X.(ArrayView)
		a := v.Elements().([]string)
		if len(a) != 2 || cap(a) != 2 || &a[0] != &data[0] {
			t.Fatalf("view of len=%d cap=%d changed backing or exposed spare capacity", len(src), cap(src))
		}
	}
	if OwnedBacking(layout.Own([]string{})) != nil || OwnedBacking(ArrayOf[struct{}]().Own(make([]struct{}, 4))) != nil {
		t.Fatal("empty and zero-width arrays must not own GC callbacks")
	}
}
