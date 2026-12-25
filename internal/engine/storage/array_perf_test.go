package storage

import "testing"

func BenchmarkFastElementsOwnedArray(b *testing.B) {
	view := Slot{Kind: ViewKind, X: OwnArray([]int{1, 2, 3, 4})}
	var dst Slot
	b.ReportAllocs()
	for b.Loop() {
		if !FastElements(&dst, &view, true) || len(dst.X.([]int)) != 4 {
			b.Fatal("owned array view was not exposed")
		}
	}
}
