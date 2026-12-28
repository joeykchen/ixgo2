package storage

import "testing"

func BenchmarkFastElementsOwnedArray(b *testing.B) {
	view := View(ArrayOf[int]().Own([]int{1, 2, 3, 4}))
	var dst Slot
	b.ReportAllocs()
	for b.Loop() {
		if !FastElements(&dst, &view, true) || len(dst.X.([]int)) != 4 {
			b.Fatal("owned array view was not exposed")
		}
	}
}

func BenchmarkArrayView(b *testing.B) {
	r := []Slot{{X: make([]int, 16)}, {}}
	layout := ArrayOf[int]()
	for _, tc := range []struct {
		name    string
		n       int
		pointer bool
	}{{"copy", 8, false}, {"pointer", 8, true}, {"full", 16, true}} {
		b.Run(tc.name, func(b *testing.B) {
			convert := layout.Convert(1, 0, tc.n, tc.pointer)
			b.ReportAllocs()
			for b.Loop() {
				convert(r)
			}
		})
	}
	cell := View(layout.Own(make([]int, 8)))
	b.Run("load", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			r[1] = Read(cell)
		}
	})
	b.Run("store", func(b *testing.B) {
		src := Slot{X: make([]int, 8)}
		b.ReportAllocs()
		for b.Loop() {
			StoreSlot(&cell, &src)
		}
	})
}
