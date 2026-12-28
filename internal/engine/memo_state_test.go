//go:build !ixgo2_nomemo

package engine

import "testing"

func TestMemoAddress(t *testing.T) {
	for _, addr := range []Slot{{I: -1}, {X: new(Slot)}, {X: new(heapObject)}, {X: new(nativeRecord)}, {X: new(int64)}, {X: new(float32)}, {X: new(uintptr)}} {
		if !memoAddress(&addr) {
			t.Errorf("discarded %T", addr.X)
		}
	}
	for _, x := range []any{nil, (*Slot)(nil), (*nativeRecord)(nil), (*heapObject)(nil), (*int)(nil), []int{1}, projectedPointer{}, fieldOwner{}, new(struct{})} {
		if memoAddress(&Slot{X: x}) {
			t.Errorf("accepted %T", x)
		}
	}
}
