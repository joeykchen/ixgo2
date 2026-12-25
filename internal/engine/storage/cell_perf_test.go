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
