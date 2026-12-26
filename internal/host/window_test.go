package host

import (
	"math"
	"reflect"
	"slices"
	"testing"
)

func TestOverlappingWindows(t *testing.T) {
	type Number int
	x := make([]int, 8)
	typ := reflect.TypeFor[[]Number]()
	var first, last reflect.Value
	var a Aliases[string]
	a.Borrow([]Window[string]{
		{reflect.ValueOf(x[4:5:6]), typ, "owner", &last},
		{reflect.ValueOf(x[:0:3]), typ, "", &first},
		{reflect.ValueOf(x[2:3:5]), typ, "", nil},
		{reflect.ValueOf(x[2:3:5]), typ, "", nil},
		{reflect.ValueOf(x[6:]), typ, "", nil},
	})
	covered := 0
	for p := range a.Stores {
		covered += p.Source.Len()
		if p.Meta != "owner" || p.Source.Len() != p.Native.Len() {
			t.Fatalf("bad copy span %+v", p)
		}
	}
	if covered != 6 || first.Len() != 0 || first.Cap() != 3 || last.Cap() != 2 {
		t.Fatalf("copy extent %d, first %v, last %v", covered, first, last)
	}
	if _, ok := a.Lookup(reflect.ValueOf(x[6:]), typ); ok {
		t.Fatal("adjacent slice was borrowed")
	}
	if a.Element(reflect.ValueOf(&x[4])).Interface() != last.Index(0).Addr().Interface() {
		t.Fatal("detached element")
	}
	if a.Element(reflect.ValueOf(&x[6])).IsValid() {
		t.Fatal("accepted element past capacity")
	}
	sub, ok := a.Lookup(reflect.ValueOf(x[1:2:3]), typ)
	if !ok || sub.Pointer() != first.Slice(1, 2).Pointer() {
		t.Fatal("lost source subview")
	}
	p, ok := a.Original(sub)
	if !ok || p.Source.Pointer() != reflect.ValueOf(&x[1]).Pointer() || p.Source.Len() != 1 || p.Source.Cap() != 2 {
		t.Fatal("lost host subview")
	}
}

func TestReturnedWindows(t *testing.T) {
	x := make([]int, 7)
	typ := reflect.TypeFor[[]int8]()
	var a Aliases[int]
	checked := 0
	a.Return([]Window[int]{
		{reflect.ValueOf(x[2:3]), typ, 1, nil},
		{reflect.ValueOf(x[:2:4]), typ, 1, nil},
	}, func(meta, size int) {
		checked++
		if meta != 1 || size != len(x) || len(slices.Collect(a.Stores)) > 0 {
			t.Fatalf("checked %d, %d", meta, size)
		}
	})
	left, ok := a.Original(reflect.ValueOf(x[:2:4]))
	right, ok2 := a.Original(reflect.ValueOf(x[2:3]))
	if checked != 1 || !ok || !ok2 || left.Source.Slice(2, 3).Pointer() != right.Source.Pointer() {
		t.Fatal("returned slices lost their shared storage")
	}
}

func TestContainerIndex(t *testing.T) {
	x := reflect.ValueOf(map[string]int{})
	a, b := reflect.ValueOf(map[string]uint{}), reflect.ValueOf(map[string]float64{})
	var table Aliases[int]
	table.Add(x, a, 1)
	table.Add(x, b, 2)
	for i, v := range []reflect.Value{a, b} {
		got, ok := table.Lookup(x, v.Type())
		rev, found := table.Original(v)
		if !ok || got != v || !found || rev.Meta != i+1 || rev.Source != x {
			t.Errorf("failed lookup for %v", v.Type())
		}
	}
}

func TestInterleavedLayouts(t *testing.T) {
	type A int
	type B int
	src := make([]int, 6)
	ta, tb := reflect.TypeFor[[]A](), reflect.TypeFor[[]B]()
	var left, right, other reflect.Value
	windows := []Window[int]{
		{reflect.ValueOf(src[2:4:4]), ta, 1, &right},
		{reflect.ValueOf(src[1:3:5]), tb, 2, &other},
		{reflect.ValueOf(src[:1:4]), ta, 1, &left},
	}
	var aliases Aliases[int]
	aliases.Borrow(windows)
	left.Slice(0, 3).Index(2).SetInt(9)
	if right.Index(0).Int() != 9 || other.Index(1).Int() != 0 {
		t.Fatal("an interleaved type split matching views or aliased a different layout")
	}
	if count := len(slices.Collect(aliases.Stores)); count != 2 {
		t.Fatalf("got %d copy spans, want one per layout", count)
	}

	var back Aliases[int]
	var sizes []int
	back.Return(windows, func(_ int, size int) { sizes = append(sizes, size) })
	first, ok := back.Original(reflect.ValueOf(src[:1:4]))
	last, found := back.Original(reflect.ValueOf(src[2:4:4]))
	if !ok || !found || first.Source.Slice(2, 3).Pointer() != last.Source.Pointer() {
		t.Fatal("return detached matching views")
	}
	if len(sizes) != 2 || sizes[0] != 4 || sizes[1] != 4 {
		t.Fatalf("return checked %v, want [4 4]", sizes)
	}
}

func TestCopyElements(t *testing.T) {
	type Sample float32
	const bits = 0x7f800001 // signaling NaN
	src := []float32{1, math.Float32frombits(bits)}
	var named [2]Sample
	CopyElements(reflect.ValueOf(&named).Elem(), reflect.ValueOf(src))
	named[0]++
	CopyElements(reflect.ValueOf(src), reflect.ValueOf(named))
	if src[0] != 2 || math.Float32bits(src[1]) != bits {
		t.Fatalf("round trip returned %v, %#x", src[0], math.Float32bits(src[1]))
	}
}

func TestBorrowedHeaderSnapshot(t *testing.T) {
	src := []int{1, 2}
	var a Aliases[int]
	a.Borrow([]Window[int]{{reflect.ValueOf(&src).Elem(), reflect.TypeFor[[]int8](), 1, nil}})
	src = nil
	stores := slices.Collect(a.Stores)
	if len(stores) != 1 || stores[0].Source.Len() != 2 {
		t.Fatal("replacing the original header changed the copy span")
	}
}

func TestRepeatedWindows(t *testing.T) {
	src := make([]int, 4)
	var targets [64]reflect.Value
	windows := make([]Window[int], len(targets))
	for i := range windows {
		windows[i] = Window[int]{reflect.ValueOf(src[:1+i%2]), reflect.TypeFor[[]int8](), i + 1, &targets[i]}
	}
	var a Aliases[int]
	a.Borrow(windows)
	stores := slices.Collect(a.Stores)
	if len(stores) != 1 || stores[0].Meta != windows[0].Meta || stores[0].Native.Len() != cap(src) {
		t.Fatal("duplicate headers changed the first copy span")
	}
	var latest [3]int
	for _, w := range windows {
		if w.Target.Pointer() != stores[0].Native.Pointer() || w.Target.Len() != w.Source.Len() || w.Target.Cap() != cap(src) {
			t.Fatal("duplicate target lost its view")
		}
		latest[w.Source.Len()] = w.Meta
	}
	for _, v := range targets[:2] {
		if p, ok := a.Original(v); !ok || p.Meta != latest[v.Len()] {
			t.Fatal("lookup lost the last header")
		}
	}
	if len(a.entries) != 3 {
		t.Fatalf("got %d entries, want two headers and a copy span", len(a.entries))
	}
}

func BenchmarkRepeatedWindows(b *testing.B) {
	src := reflect.ValueOf([]int{1, 2})
	windows := make([]Window[int], 512)
	for i := range windows {
		windows[i] = Window[int]{src, reflect.TypeFor[[]int8](), i + 1, nil}
	}
	b.ReportAllocs()
	for b.Loop() {
		var a Aliases[int]
		a.Borrow(windows)
	}
}
