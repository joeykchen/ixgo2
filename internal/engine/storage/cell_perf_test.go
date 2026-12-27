package storage

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func BenchmarkSnapshotPlainSlots(b *testing.B) {
	src := make([]Slot, 64)
	for i := range src {
		src[i] = vm.Integer(i)
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = Snapshot(src)
	}
}

func TestSnapshotPlainSlotValues(t *testing.T) {
	src := []Slot{vm.Integer(1), vm.Number(2.5), vm.Boolean(true), vm.Str("ok")}
	got := Snapshot(src)
	if len(got) != len(src) {
		t.Fatal(len(got))
	}
	for i := range src {
		if got[i] != src[i] {
			t.Fatalf("slot %d = %#v, want %#v", i, got[i], src[i])
		}
	}
}

func TestSnapshotRetainsNestedAndViewSemantics(t *testing.T) {
	nested := Fields{vm.Integer(7)}
	view := Scalar[int]{9}
	src := []Slot{{X: nested}, View(&view)}
	got := Snapshot(src)
	nested[0].I = 8
	view[0] = 10
	if got[0].X.(Fields)[0].I != 7 {
		t.Fatal("nested fields were not cloned")
	}
	if got[1].I != 9 {
		t.Fatal("view was not loaded")
	}
}

func BenchmarkSnapshotNestedSlots(b *testing.B) {
	src := make([]Slot, 16)
	for i := range src {
		src[i] = Slot{X: Fields{vm.Integer(i)}}
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = Snapshot(src)
	}
}

func BenchmarkCopyRecords(b *testing.B) {
	layout := NewLayout(Slot{X: Fields{{}, {}}}, 2)
	src, dst := layout.Make(1024, 1024), layout.Make(1024, 1024)
	src[1023].X.(Fields)[1].I = 42
	run := func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			CopyRecords(dst, src)
		}
		if Read(dst[1023].X.(Fields)[1]).I != 42 {
			b.Fatal("missing last field")
		}
	}
	b.Run("flat", run)
	dst[1023].X.(Fields)[1] = View(new(Scalar[int]))
	b.Run("live", run)
}
