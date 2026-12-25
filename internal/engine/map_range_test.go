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
	fn := Function{FunctionCode: FunctionCode{Code: code}}
	fn.planLocalOps()
	if fn.ExecutionCode()[0].B != 6 || code[0].B != 0 {
		t.Fatal("expected range hint in execution code only")
	}
	code = fn.ExecutionCode()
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
		if new(Func).runMapRange(&Frame{Fn: &fn}, r, &pc, &left) || pc != 1 || left != cost-1 || r[1].Text != "stale" || r[6].I != 0 {
			t.Fatal("short budget consumed the loop")
		}
		left = cost
		if !new(Func).runMapRange(&Frame{Fn: &fn}, r, &pc, &left) || pc != len(code) || left != 0 || r[1] != (Slot{}) || r[2].B || r[6].I != want {
			t.Fatalf("pc=%d, left=%d, registers=%+v", pc, left, r)
		}
	}
}

func TestMapRangeFallback(t *testing.T) {
	code := [...]Instruction{
		{Op: OpMapIter, D: 1},
		{Op: OpMapNext, D: 2, A: 1},
		{Op: vm.False, D: 5, A: 2},
		{Op: vm.IAddImm, D: 3, A: 3, B: 1},
		{Op: vm.Jump, D: 1},
		{Op: vm.Zero, D: 1},
	}
	if (&Function{FunctionCode: FunctionCode{Code: code[:]}}).mapRangeEnd(1) != 5 {
		t.Fatal("immediate mistaken for iterator register")
	}
	for _, change := range []struct {
		pc int
		in Instruction
	}{
		{1, Instruction{Op: OpMapNext, D: 1, A: 1}},
		{2, Instruction{Op: vm.False, D: 4, A: 2}},
		{3, Instruction{Op: vm.IDiv, D: 3}},
		{3, Instruction{Op: vm.Jump, D: 3}},
		{3, Instruction{Op: vm.True, D: 5, A: 2}},
		{3, Instruction{Op: vm.False, D: 4, A: 1}},
		{3, Instruction{Op: vm.Move, A: 1}},
		{3, Instruction{Op: vm.CopyInt, D: 1}},
		{3, Instruction{Op: vm.IAdd, D: 3, B: 1}},
		{3, Instruction{Op: OpMapClear}},
		{3, Instruction{Op: OpCall}},
		{4, Instruction{Op: vm.Jump, D: 2}},
		{5, Instruction{Op: vm.Zero, D: 3}},
	} {
		candidate := code
		candidate[change.pc] = change.in
		if (&Function{FunctionCode: FunctionCode{Code: candidate[:]}}).mapRangeEnd(1) != 0 {
			t.Errorf("accepted %+v at pc %d", change.in, change.pc)
		}
	}
}

func TestMapRangeBranchCost(t *testing.T) {
	code := []Instruction{
		{Op: OpMapIter, D: 1},
		{Op: OpMapNext, D: 2, A: 1, B: 2},
		{Op: vm.False, D: 6, A: 2},
		{Op: vm.JumpILtImm, D: 5, A: 3},
		{Op: vm.IAdd, D: 5, A: 5, B: 4},
		{Op: vm.Jump, D: 1},
		{Op: vm.Zero, D: 1},
	}
	fn := Function{FunctionCode: FunctionCode{Code: code}}
	code[0].B = fn.mapRangeEnd(1)
	if code[0].B != 6 {
		t.Fatal("rejected forward branch")
	}
	r := make([]Slot, 6)
	r[0] = storage.MapSlot(int(Integer<<8|Integer), map[int]int{-1: 10, 1: 20, 2: 22})
	// Allow all three bodies. The negative key skips exactly one add.
	pc, left := 1, 3+3*5
	if !new(Func).runMapRange(&Frame{Fn: &fn}, r, &pc, &left) || pc != len(code) || left != 1 || r[5].I != 42 {
		t.Fatalf("pc=%d left=%d result=%d", pc, left, r[5].I)
	}
}
