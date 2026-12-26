package host

import (
	"reflect"
	"runtime"
	"strconv"
	"testing"
)

func TestOriginalSubviews(t *testing.T) {
	// One wide window covers the narrower windows that follow it.
	host := make([]int, 256)
	typ := reflect.TypeFor[[]int8]()
	windows := []Window[int]{{reflect.ValueOf(host[:1:128]), typ, 1, nil}}
	for i := 1; i < 128; i++ {
		windows = append(windows, Window[int]{reflect.ValueOf(host[i : i+1 : i+1]), typ, 1, nil})
	}
	var a Aliases[int]
	a.Return(windows, nil)
	base, _ := a.Original(windows[0].Source)
	view := reflect.ValueOf(host[32:34:120])
	p, ok := a.Original(view)
	if !ok || p.Source.Len() != 2 || p.Source.Cap() != 88 || p.Source.Pointer() != base.Source.Slice(32, 34).Pointer() {
		t.Fatalf("lost the enclosing window for %v", view)
	}
	if _, ok := a.Original(reflect.ValueOf(host[32:34:129])); ok {
		t.Fatal("accepted a view extending past the borrowed capacity")
	}

	// New host storage may arrive after the first subview lookup.
	row := reflect.ValueOf(host[128:256])
	if _, ok := a.Original(row); ok {
		t.Fatal("matched an adjacent window")
	}
	a.Return([]Window[int]{{row, typ, 2, nil}}, nil)
	next, ok := a.Original(row.Slice(2, 4))
	if !ok || next.Meta != 2 || next.Source.Len() != 2 {
		t.Fatal("newly returned window was not searchable")
	}
}

// Include building the table once per batch, just like a host call.
func BenchmarkOriginalSubviews(b *testing.B) {
	for _, n := range []int{16, 64, 512} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			pairs := make([]Pair[int], n)
			views := make([]reflect.Value, n)
			for j := range pairs {
				pairs[j] = Pair[int]{reflect.ValueOf(make([]int, 3)), reflect.ValueOf(make([]int8, 3)), j}
				views[j] = pairs[j].Native.Slice(1, 2)
			}
			b.ReportAllocs()
			for b.Loop() {
				var a Aliases[int]
				for _, p := range pairs {
					a.Add(p.Source, p.Native, p.Meta)
				}
				for j, v := range views {
					if p, ok := a.Original(v); !ok || p.Meta != j {
						b.Fatal(j)
					}
				}
			}
		})
	}
}

func TestOriginalAfterGrowth(t *testing.T) {
	var a Aliases[int]
	native := reflect.ValueOf(make([]int8, 6))
	a.Add(reflect.ValueOf([]int{0, 1, 2, 3, 4, 5}), native, 1)
	view := native.Slice3(1, 3, 5)
	for pass, n := range []int{32, 512} {
		for range n {
			a.Add(reflect.ValueOf(make([]int, 3)), reflect.ValueOf(make([]int8, 3)), 0)
		}
		runtime.GC()
		p, ok := a.Original(view)
		if !ok || p.Meta != pass+1 || p.Source.Len() != 2 || p.Source.Cap() != 4 || p.Source.Index(0).Int() != int64(p.Meta) {
			t.Fatalf("after adding %d entries: got %+v, %v", n, p, ok)
		}
		if pass == 0 {
			// Replace the exact header after building the first range index.
			a.Add(reflect.ValueOf([]int{0, 2, 4, 6, 8, 10}), native, 2)
		}
	}
}

// Isolate the lazy index allocation from building the alias table.
func BenchmarkIndexRanges(b *testing.B) {
	var a Aliases[int]
	for range 512 {
		a.Add(reflect.ValueOf(make([]int, 3)), reflect.ValueOf(make([]int8, 3)), 1)
	}
	a.Add(reflect.ValueOf(map[int]int{}), reflect.ValueOf(map[int]int8{}), 2)
	b.ReportAllocs()
	for b.Loop() {
		a.indexRanges()
	}
}
