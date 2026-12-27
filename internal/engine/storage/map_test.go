package storage

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestSharedMapSlots(t *testing.T) {
	checkSharedMap(t, "x", 12, vm.Str("x"), vm.Integer(12))
	checkSharedMap(t, 12, true, vm.Integer(12), vm.Boolean(true))
	checkSharedMap(t, true, 0.25, vm.Boolean(true), vm.Number(0.25))
	checkSharedMap(t, 0.25, "x", vm.Number(0.25), vm.Str("x"))
	for _, x := range []any{nil, (*int)(nil), 42, "text"} {
		checkSharedMap[string, any](t, "x", x, vm.Str("x"), Slot{X: x})
	}
}

func checkSharedMap[K MapScalar, V comparable](t *testing.T, key K, value V, k, v Slot) {
	t.Helper()
	layout := MapOf[K, V]()
	if layout.Bind(func(map[K]V) bool { return false }) != nil {
		t.Fatal("accepted an incompatible result type")
	}
	regs := []Slot{{X: layout.Make(0)}, {}}
	m := regs[0].X
	layout.Put(m, k, v)
	live := MapEntries[K, V](regs[0].X)
	if got, ok := live[key]; !ok || got != value {
		t.Fatalf("host lookup %v: %v, %v", key, got, ok)
	}
	if got, ok := layout.Lookup(m, k); !ok || got != v {
		t.Fatalf("slot lookup %v: %v, %v", key, got, ok)
	}
	for arity := range uint16(3) {
		stale := Slot{Kind: vm.IntKind, I: 7, F: 1, B: true, Text: "stale", X: new(int)}
		out := []Slot{{B: true}, stale, stale}
		targets := MapOutputs{OK: &out[0].B}
		if arity > 0 {
			targets.Key = &out[1]
		}
		if arity > 1 {
			targets.Value = &out[2]
		}
		layout.Range(m, targets, vm.ValueLoop{}, 0)
		want := []Slot{{}, stale, stale}
		copy(want[1:arity+1], []Slot{k, v})
		if out[0].B || out[1] != want[1] || out[2] != want[2] {
			t.Fatalf("range arity %d: got %+v, want %+v", arity, out, want)
		}
	}
	snapshot := layout.Snapshot(m).(map[K]V)
	call := layout.Bind(func(x map[K]V) int {
		n := len(x)
		delete(x, key)
		return n
	})
	call(regs, 1, 0, 0)
	if got, ok := snapshot[key]; !ok || got != value || layout.Len(m) != 0 || regs[1].I != 1 {
		t.Fatal("host mutation lost identity or modified snapshot")
	}
}

func TestNilMapSlot(t *testing.T) {
	if slot := MapSlot[string, int](1, nil); slot != (Slot{}) || MapEntries[string, int](slot.X) != nil {
		t.Fatal(slot)
	}
}
