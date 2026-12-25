package engine

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestMapRangeBudget(t *testing.T) {
	code := []Instruction{
		{Op: OpMapIter, D: 1},
		{Op: OpMapNext, D: 2, A: 1, B: 2},
		{Op: vm.False, D: 6, A: 2},
		{Op: vm.IMul, D: 5, A: 3, B: 4},
		{Op: vm.IAdd, D: 6, A: 6, B: 5},
		{Op: vm.Jump, D: 1},
		{Op: vm.Zero, D: 1},
	}
	for _, m := range []map[int]int{{}, {2: 3, 4: 9}} {
		want := 0
		for k, v := range m {
			want += k * v
		}
		r := make([]Slot, 7)
		r[0] = storage.MapSlot(int(Integer<<8|Integer), m)
		r[1] = vm.Str("stale")
		cost := 3 + 5*len(m)
		pc, left := 1, cost-1
		if rangeScalars(code, r, &code[0], &pc, &left) || pc != 1 || left != cost-1 || r[1].Text != "stale" || r[6].I != 0 {
			t.Fatal("short budget consumed the loop")
		}
		left = cost
		if !rangeScalars(code, r, &code[0], &pc, &left) || pc != len(code) || left != 0 || r[1] != (Slot{}) || r[2].B || r[6].I != want {
			t.Fatalf("pc=%d, left=%d, registers=%+v", pc, left, r)
		}
	}
}
