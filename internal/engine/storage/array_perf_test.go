package storage

import "testing"

func BenchmarkFastElementsOwnedInt(b *testing.B) {
	data := []int{1, 2, 3, 4}
	cell := View(OwnArray(data))
	var dst Slot
	b.ReportAllocs()
	for b.Loop() {
		if !FastElements(&dst, &cell, true) || dst.X.([]int)[0] != 1 {
			b.Fatal(dst)
		}
	}
}

func BenchmarkFastElementsCustomView(b *testing.B) {
	data := []int{1, 2, 3, 4}
	cell := View(testArrayView{values: data})
	var dst Slot
	b.ReportAllocs()
	for b.Loop() {
		if !FastElements(&dst, &cell, true) || dst.X.([]int)[0] != 1 {
			b.Fatal(dst)
		}
	}
}
