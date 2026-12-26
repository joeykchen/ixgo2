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
	var f Func
	top := Frame{Fn: &fn}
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
		if f.runMapRange(&top, r, &pc, &left) || pc != 1 || left != cost-1 || r[1].Text != "stale" || r[6].I != 0 {
			t.Fatal("short budget consumed the loop")
		}
		left = cost
		if !f.runMapRange(&top, r, &pc, &left) || pc != len(code) || left != 0 || r[1] != (Slot{}) || r[2].B || r[6].I != want {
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
	fn := Function{FunctionCode: FunctionCode{Code: code[:]}}
	if fn.mapRangeEnd(1) != 5 {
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
		fn.Code = candidate[:]
		if fn.mapRangeEnd(1) != 0 {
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
	var f Func
	top := Frame{Fn: &fn}
	code[0].B = fn.mapRangeEnd(1)
	if code[0].B != 6 {
		t.Fatal("rejected forward branch")
	}
	r := make([]Slot, 6)
	r[0] = storage.MapSlot(int(Integer<<8|Integer), map[int]int{-1: 10, 1: 20, 2: 22})
	// Allow all three bodies. The negative key skips exactly one add.
	pc, left := 1, 3+3*5
	if !f.runMapRange(&top, r, &pc, &left) || pc != len(code) || left != 1 || r[5].I != 42 {
		t.Fatalf("pc=%d left=%d result=%d", pc, left, r[5].I)
	}
}

func TestMapRangeLocalCall(t *testing.T) {
	// Reuse the same argument as a destination. The final copy is
	// forwarded, but its original instruction still consumes budget.
	helper := &Function{FunctionCode: FunctionCode{
		Size: 6, BodyEnd: 4, Params: []Kind{Integer, Integer}, Results: []Kind{Integer},
		Literals: []Literal{{Index: 2, Val: vm.Integer(7)}},
		Code: []Instruction{
			{Op: vm.IMul, D: 3, A: 1, B: 2},
			{Op: vm.IAddImm, D: 4, A: 3, B: 1},
			{Op: vm.CopyInt, D: 5, A: 4},
			{Op: OpReturn, D: 5},
		},
	}}
	helper.Scalar = true
	helper.Leaf = helper.planLeaf(nil)
	fn := &Function{Module: &Program{code: Code{Funcs: []*Function{helper}}}, FunctionCode: FunctionCode{
		Size: 6, Code: []Instruction{
			{Op: OpMapIter, D: 1},
			{Op: OpMapNext, D: 2, A: 1, B: 2},
			{Op: vm.False, D: 6, A: 2},
			{Op: OpCall, D: 3, B: 3},
			{Op: vm.IAdd, D: 5, A: 5, B: 3},
			{Op: vm.Jump, D: 1},
			{Op: vm.Zero, D: 1},
		},
	}}
	fn.planLocalOps()
	if fn.ExecutionCode()[0].B != 6 || fn.Code[0].B != 0 {
		t.Fatal("missing execution-only plan")
	}
	var f Func
	stack := make([]Slot, fn.Size+helper.Size)
	top := Frame{Fn: fn}
	r := stack[:fn.Size]
	r[0] = storage.MapSlot(int(Integer<<8|Integer), map[int]int{10: 2, 20: 5})
	const cost = 3 + 2*(5+4)
	pc, left := 1, cost
	if f.runMapRange(&top, r, &pc, &left) {
		t.Fatal("ran without child slots")
	}
	f.state.Regs = stack
	top.nextBase = uint32(fn.Size + 1)
	if f.runMapRange(&top, r, &pc, &left) {
		t.Fatal("used a reserved window")
	}
	top.nextBase = uint32(fn.Size)
	left--
	if f.runMapRange(&top, r, &pc, &left) || left != cost-1 || pc != 1 {
		t.Fatal("ran with insufficient budget")
	}
	left++
	if !f.runMapRange(&top, r, &pc, &left) || left != 0 || pc != 7 || r[5].I != 51 {
		t.Fatal(pc, left, r)
	}
	for _, v := range stack[fn.Size:] {
		if v != (Slot{}) {
			t.Fatal("retained scratch value", v)
		}
	}
	for _, bad := range []Instruction{{Op: vm.Jump, D: 5}, {Op: OpMapClear}, {Op: OpCall, D: 1, B: 3}, {Op: OpCall, D: 3, B: 1}} {
		fn.Code[4] = bad
		if fn.mapRangeEnd(1) != 0 {
			t.Fatal("unsafe body", bad)
		}
	}
}

// Begin at Next with an existing cursor and compare every possible budget
// cut with ordinary instruction dispatch, including a skipped body.
func TestMapChunkBudget(t *testing.T) {
	fn := &Function{FunctionCode: FunctionCode{Size: 6, Code: []Instruction{
		{Op: OpMapIter, D: 1},
		{Op: OpMapNext, D: 2, A: 1, B: 2},
		{Op: vm.False, D: 6, A: 2},
		{Op: vm.JumpILtImm, D: 5, A: 3},
		{Op: vm.IAdd, D: 5, A: 5, B: 4},
		{Op: vm.Jump, D: 1},
		{Op: vm.Zero, D: 1},
	}}}
	fn.planLocalOps()
	if fn.ExecutionCode()[1].Op != opMapChunk || fn.Code[1].Op != OpMapNext ||
		fn.ExecutionCode()[6].Op != opMapEnd || fn.Code[6].Op != vm.Zero {
		t.Fatal("missing runtime-only range plan")
	}
	for _, k := range []int{-1, 1} {
		m := storage.MapSlot(int(Integer<<8|Integer), map[int]int{k: 42})
		cost := 8
		if k < 0 {
			cost--
		}
		step := func(fuse bool, budget int) (int, [4]Slot) {
			i := &Instance{elideReady: fuse}
			f := NewFunc(i, fn)
			cursor := f.state.startMapIter(m, true)
			f.state.Regs[1] = cursor
			f.state.Regs[3] = vm.Str("old key")
			f.state.Regs[4] = Slot{X: "old value"}
			f.pushEntry()
			f.state.top().PC = 1
			if err := ExecuteBatch(f, &budget, nil, nil); err != ErrBudget || budget != 0 {
				t.Fatal(err, budget)
			}
			if f.state.top().PC == 7 {
				cursor = Slot{}
			}
			if f.state.Regs[1] != cursor {
				t.Fatal("wrong cursor lifetime")
			}
			return f.state.top().PC, [4]Slot(f.state.Regs[2:])
		}
		for cut := 1; cut <= cost; cut++ {
			pc, want := step(false, cut)
			if got, r := step(true, cut); got != pc || r != want {
				t.Fatalf("key %d budget %d: pc %d, %v; want %d, %v", k, cut, got, r, pc, want)
			}
		}
	}
}

// Compare all registers at each suspension, including the temporary outputs
// of Next and assignments that cannot write directly to a loop variable.
func TestMapChunkAssignments(t *testing.T) {
	key := Instruction{Op: vm.CopyInt, D: 5, A: 3}
	value := Instruction{Op: vm.CopyInt, D: 6, A: 4}
	for _, body := range [][]Instruction{
		{key, value, {Op: vm.IAdd, D: 7, A: 5, B: 6}},
		{value, {Op: vm.IMul, D: 7, A: 6, B: 6}},
		{key, value, {Op: vm.IAdd, D: 7, A: 3, B: 4}},
		{key, value, {Op: vm.Zero, D: 5}},
		{key, value, {Op: vm.CopyInt, D: 3, A: 6}},
		{key, {Op: vm.CopyInt, D: 5, A: 4}},
		{key, {Op: vm.CopyInt, D: 6, A: 3}},
		{{Op: vm.CopyFloat, D: 5, A: 3}, value},
		{{Op: vm.CopyInt, D: 4, A: 3}, value},
		{key, {Op: vm.NextImm, D: 5, A: 5, B: 100}},
	} {
		end := Reg(4 + len(body))
		code := []Instruction{
			{Op: OpMapIter, D: 1},
			{Op: OpMapNext, D: 2, A: 1, B: 2},
			{Op: vm.False, D: end, A: 2},
		}
		code = append(code, body...)
		code = append(code, Instruction{Op: vm.Jump, D: 1}, Instruction{Op: vm.Zero, D: 1})
		fn := &Function{FunctionCode: FunctionCode{Size: 8, Code: code}}
		fn.planLocalOps()
		if fn.ExecutionCode()[1].Op != opMapChunk {
			t.Fatal("missing chunk", body)
		}
		m := storage.MapSlot(int(Integer<<8|Integer), map[int]int{3: 7})
		step := func(fuse bool, budget int) (int, [6]Slot) {
			f := NewFunc(&Instance{elideReady: fuse}, fn)
			f.state.Regs[1] = f.state.startMapIter(m, true)
			for j := 3; j < 8; j++ {
				f.state.Regs[j] = Slot{Text: "stale", X: "stale"}
			}
			f.pushEntry()
			f.state.top().PC = 1
			if err := ExecuteBatch(f, &budget, nil, nil); err != ErrBudget || budget != 0 {
				t.Fatal(err, budget)
			}
			return f.state.top().PC, [6]Slot(f.state.Regs[2:])
		}
		for cut := 1; cut <= int(end)+2; cut++ {
			pc, want := step(false, cut)
			if got, r := step(true, cut); got != pc || r != want {
				t.Fatalf("body %v budget %d got pc=%d %v, want pc=%d %v", body, cut, got, r, pc, want)
			}
		}
	}
}
