package engine

import (
	"reflect"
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
	fn.planMapRange(1)
	if fn.ExecutionCode()[0].B != 5 {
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
		fn.Exec = nil
		fn.planMapRange(1)
		if fn.ExecutionCode()[0].B != 0 {
			t.Errorf("accepted %+v at pc %d", change.in, change.pc)
		}
	}
}

func mapLoopCode(outputs Reg, body ...Instruction) []Instruction {
	end := Reg(4 + len(body))
	code := []Instruction{
		{Op: OpMapIter, D: 1},
		{Op: OpMapNext, D: 2, A: 1, B: outputs},
		{Op: vm.False, D: end, A: 2},
	}
	code = append(code, body...)
	return append(code, Instruction{Op: vm.Jump, D: 1}, Instruction{Op: vm.Zero, D: 1})
}

func TestMapCursorPlan(t *testing.T) {
	// Writes, division and yield need ordinary dispatch, but not a new cursor.
	for _, tc := range []struct {
		body  Instruction
		reuse bool
	}{
		{Instruction{Op: opSetI, D: 4, A: 3, B: 5}, true},
		{Instruction{Op: vm.IDiv, D: 5, A: 3, B: 4}, true},
		{Instruction{Op: OpYield}, true},
		{Instruction{Op: OpMapDelete, D: 0, A: 3}, true},
		{Instruction{Op: opGetI, D: 1, A: 4, B: 3}, false},
		{Instruction{Op: OpMapGetOK, D: 0, A: 4, B: 3}, false},
		{Instruction{Op: vm.Move, D: 5, A: 1}, false},
		{Instruction{Op: vm.Jump, D: 0}, false},
		{Instruction{Op: OpIndirect}, false},
	} {
		code := mapLoopCode(2, tc.body)
		fn := Function{Module: &Program{}, FunctionCode: FunctionCode{Code: code}}
		fn.planMapRange(1)
		exec := fn.ExecutionCode()
		if (exec[0].Op == opMapCursor) != tc.reuse || (exec[5].Op == opMapEnd) != tc.reuse ||
			exec[0].B != 0 || exec[1].Op != OpMapNext || exec[3] != tc.body ||
			code[0].Op != OpMapIter || code[5].Op != vm.Zero {
			t.Errorf("body %+v, reuse %v: %+v", tc.body, tc.reuse, exec)
		}
	}
}

func TestMapReadPlan(t *testing.T) {
	read := Instruction{Op: opGetI, D: 5, A: 4, B: 3}
	copyRow := Instruction{Op: vm.Move, D: 7, A: 4}
	for _, body := range [][]Instruction{
		{read, read},
		{read, {Op: OpYield}},
		{read, {Op: opSetI, D: 4, A: 3, B: 5}},
		{read, {Op: vm.IDiv, D: 5, A: 5, B: 3}},
		{read, {Op: vm.Move, D: 7, A: 1}},
		{{Op: vm.Move, D: 1, A: 4}, read},
		{{Op: opGetAny, D: 5, A: 4, B: 3}},
		{copyRow, read, {Op: vm.Jump, D: 3}},
	} {
		code := mapLoopCode(2, body...)
		end := len(code) - 1
		fn := Function{Module: &Program{}, FunctionCode: FunctionCode{Size: 8, Code: code}}
		fn.planMapRange(1)
		if exec := fn.ExecutionCode(); exec[0].B != 0 || exec[1].Op != OpMapNext || exec[end].B != 0 {
			t.Errorf("unexpected batch for %v: %v", body, exec)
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
	fn.planMapRange(1)
	if fn.ExecutionCode()[0].B != 6 {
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
		fn.Exec = nil
		fn.planMapRange(1)
		if fn.ExecutionCode()[0].B != 0 {
			t.Fatal("unsafe body", bad)
		}
	}
}

// Begin at Next with an existing cursor. Include short budgets, empty maps,
// a skipped body and different register tags in the same comparison.
func TestMapChunkBudget(t *testing.T) {
	ints := func(m map[int]int) Slot { return storage.MapSlot(int(Integer<<8|Integer), m) }
	branch := []Instruction{{Op: vm.JumpILtImm, D: 5, A: 3}, {Op: vm.IAdd, D: 5, A: 5, B: 4}}
	checkMapChunk(t, 2, ints(map[int]int{-1: 42}), branch, 3, 7)
	checkMapChunk(t, 2, ints(map[int]int{1: 42}), branch, 3, 8)
	moves := []Instruction{{Op: vm.Move, D: 5, A: 3}, {Op: vm.Move, D: 6, A: 4}}
	checkMapChunk(t, 2, ints(map[int]int{}), moves, 5, 3)
	checkMapChunk(t, 2, ints(map[int]int{-1: 7}), []Instruction{moves[0], moves[1],
		{Op: vm.JumpILtImm, D: 7, A: 5}, {Op: vm.IAdd, D: 7, A: 5, B: 6}}, 5, 9)
	checkMapChunk(t, 2, storage.MapSlot(int(Text<<8|AnyKind), map[string]any{"x": 42}), moves, 5, 8)
	checkMapChunk(t, 2, storage.MapSlot(int(Floating<<8|Boolean), map[float64]bool{3.5: true}),
		[]Instruction{{Op: vm.CopyFloat, D: 5, A: 3}, {Op: vm.CopyBool, D: 6, A: 4}}, 5, 8)
}

func TestMapChunkCount(t *testing.T) {
	m := map[int]int{1: 2, 3: 4, 5: 6}
	add := Instruction{Op: vm.IAdd, D: 5, A: 5, B: 6}
	for _, body := range [][]Instruction{
		{add},
		{{Op: vm.IAdd, D: 5, A: 6, B: 5}},
		{{Op: vm.IAdd, D: 5, A: 5, B: 5}},
		{{Op: vm.IAdd, D: 5, A: 6, B: 7}},
		{{Op: vm.ISub, D: 5, A: 5, B: 6}},
		{add, {Op: vm.IAdd, D: 6, A: 6, B: 6}},
	} {
		cost := len(m)*(mapRangeOverhead+len(body)) + mapRangeOverhead
		checkMapChunk(t, 0, storage.MapSlot(int(Integer<<8|Integer), m), body, 3, cost)
		checkMapChunk(t, 0, Slot{I: int(Integer), X: scriptMap{1: {}, 3: {}, 5: {}}}, body, 3, cost)
	}
	checkMapChunk(t, 0, Slot{}, []Instruction{add}, 3, 3)
}

func TestMapChunkAssignments(t *testing.T) {
	key := Instruction{Op: vm.CopyInt, D: 5, A: 3}
	value := Instruction{Op: vm.CopyInt, D: 6, A: 4}
	m := storage.MapSlot(int(Integer<<8|Integer), map[int]int{3: 7})
	for _, tc := range []struct {
		pc   Reg
		body []Instruction
	}{
		{5, []Instruction{key, value, {Op: vm.IAdd, D: 7, A: 5, B: 6}}},
		{5, []Instruction{key, value, {Op: vm.ISub, D: 7, A: 6, B: 5}, {Op: vm.IMul, D: 7, A: 7, B: 6}}},
		{5, []Instruction{key, value, {Op: vm.IAdd, D: 7, A: 5, B: 6}, {Op: vm.Xor, D: 7, A: 7, B: 6}}},
		{5, []Instruction{key, {Op: vm.CopyFloat, D: 6, A: 4}}},
		{5, []Instruction{value, key}},
		{4, []Instruction{value, {Op: vm.IMul, D: 7, A: 6, B: 6}}},
		{3, []Instruction{key, value, {Op: vm.IAdd, D: 7, A: 3, B: 4}}},
		{3, []Instruction{key, value, {Op: vm.Zero, D: 5}}},
		{0, []Instruction{key, value, {Op: vm.CopyInt, D: 3, A: 6}}},
		{0, []Instruction{key, {Op: vm.Zero, D: 2}}},
		{3, []Instruction{key, {Op: vm.CopyInt, D: 5, A: 4}}},
		{3, []Instruction{key, {Op: vm.CopyInt, D: 6, A: 3}}},
		{5, []Instruction{{Op: vm.CopyFloat, D: 5, A: 3}, value}},
		{0, []Instruction{{Op: vm.CopyInt, D: 4, A: 3}, value}},
		{0, []Instruction{key, {Op: vm.NextImm, D: 5, A: 5, B: 100}}},
		{3, []Instruction{key, value, {Op: vm.CopyInt, D: 7, A: 5}, {Op: vm.CopyInt, D: 7, A: 3}}},
	} {
		checkMapChunk(t, 2, m, tc.body, tc.pc, 6+len(tc.body))
	}
}

// A full range must not restore stale outputs if no iteration ran. Also
// check that moving a boxed value forwards the interface, not its payload.
func TestMapChunkSharedOutputs(t *testing.T) {
	m := map[string]any{}
	slot := storage.MapSlot(int(Text<<8|AnyKind), m)
	key := Instruction{Op: vm.Move, D: 5, A: 3}
	value := Instruction{Op: vm.Move, D: 6, A: 4}
	for n := range 2 {
		if n == 1 {
			m["k"] = 42
		}
		checkMapChunk(t, 1, slot, []Instruction{key}, 4, 3+4*n)
		checkMapChunk(t, 2, slot, []Instruction{value, key}, 5, 3+5*n)
	}
}

func TestMapChunkFloatArithmetic(t *testing.T) {
	m := storage.MapSlot(int(Floating<<8|Floating), map[float64]float64{3.5: 7.25})
	for _, op := range []Opcode{vm.FAdd, vm.FSub, vm.FMul} {
		checkMapChunk(t, 2, m, []Instruction{
			{Op: vm.CopyFloat, D: 5, A: 3},
			{Op: vm.CopyFloat, D: 6, A: 4},
			{Op: op, D: 7, A: 6, B: 5},
			{Op: vm.FAdd, D: 7, A: 7, B: 5},
		}, 5, 10)
	}
}

func TestScriptMapChunkBudget(t *testing.T) {
	m := Slot{I: int(Integer), X: scriptMap{0: {X: []int{7}}}}
	checkMapChunk(t, 1, m, []Instruction{{Op: vm.IAdd, D: 5, A: 5, B: 3}}, 3, 7)
	read := Instruction{Op: opGetI, D: 5, A: 4, B: 3}
	checkMapChunk(t, 2, m, []Instruction{read}, 0, 7)
	for op, row := range map[Opcode]any{
		opGetF:                          []float64{1.25},
		opGetString:                     []string{"str"},
		seqBaseUint16Slice + seqGet:     []uint16{65535},
		seqBaseFloat32Slice + seqGet:    []float32{0.25},
		seqBaseComplex128Slice + seqGet: []complex128{1 + 2i},
	} {
		in := read
		in.Op = op
		checkMapChunk(t, 2, Slot{I: int(Integer), X: scriptMap{0: {X: row}}}, []Instruction{in}, 0, 7)
	}
	body := []Instruction{
		{Op: vm.Move, D: 7, A: 4},
		{Op: opGetI, D: 5, A: 7, B: 3},
		{Op: vm.JumpILtImm, D: 7, A: 5, B: 10},
		{Op: vm.IAdd, D: 6, A: 5, B: 6},
	}
	checkMapChunk(t, 2, m, body, 0, 9)
	checkMapChunk(t, 2, Slot{I: int(Integer)}, body, 0, 3)
}

// Require identical registers and cursor lifetime at every possible budget
// cut, including the final failed Next, False and Zero.
func checkMapChunk(t *testing.T, outputs Reg, m Slot, body []Instruction, bodyPC Reg, cost int) {
	t.Helper()
	code := mapLoopCode(outputs, body...)
	end := len(code) - 1
	vm.PlanCopies(code)
	fn := &Function{Module: &Program{}, FunctionCode: FunctionCode{Size: 8, Code: code}}
	fn.planLocalOps()
	exec := fn.ExecutionCode()
	if exec[1].Op != opMapChunk || exec[end].Op != opMapEnd || exec[end].A != bodyPC ||
		code[1].Op != OpMapNext || code[end] != (Instruction{Op: vm.Zero, D: 1}) {
		t.Fatalf("body %v planned %v, want pc %d", body, exec, bodyPC)
	}
	initial := [8]Slot{m, vm.Str("stale cursor")}
	for j := 3; j < len(initial); j++ {
		initial[j] = Slot{I: j, Text: "stale", X: "stale"}
	}
	step := func(fuse bool, budget int) (int, [6]Slot) {
		f := NewFunc(&Instance{elideReady: fuse}, fn)
		var cursor Slot
		startMapIter(&cursor, m.I, m.X, &f.state)
		copy(f.state.Regs, initial[:])
		f.state.Regs[1] = cursor
		f.pushEntry()
		f.state.top().PC = 1
		if err := ExecuteBatch(f, &budget, nil, nil); err != ErrBudget || budget != 0 {
			t.Fatal(err, budget)
		}
		if f.state.top().PC == len(code) {
			cursor = Slot{}
		}
		if f.state.Regs[1] != cursor {
			t.Fatal("wrong cursor lifetime")
		}
		return f.state.top().PC, [6]Slot(f.state.Regs[2:])
	}
	for cut := 1; cut <= cost; cut++ {
		pc, want := step(false, cut)
		if got, r := step(true, cut); got != pc || !reflect.DeepEqual(r, want) {
			t.Fatalf("body %v budget %d got pc=%d %v, want pc=%d %v", body, cut, got, r, pc, want)
		}
	}

	if outputs == 0 && !Kind(m.I).IsMap() && (len(body) != 1 || body[0].Op != vm.IAdd) {
		return // Other keyless script ranges require a real cursor.
	}

	// The complete range must publish the same registers as a
	// fully dispatched loop. Reserve the longest branch and charge only
	// the instructions actually taken.
	r := initial
	budget := mapRangeOverhead + mapLength(m)*(int(end)-1)
	pc, left := 1, budget
	var f Func
	if !f.runMapRange(&Frame{Fn: fn}, r[:], &pc, &left) {
		t.Fatal("full range rejected", body)
	}
	wantPC, want := step(false, cost)
	if pc != wantPC || left != budget-cost || r[1] != (Slot{}) || !reflect.DeepEqual([6]Slot(r[2:]), want) {
		t.Fatalf("body %v full range pc=%d left=%d regs=%v, want pc=%d left=%d regs=%v", body, pc, left, r[2:], wantPC, budget-cost, want)
	}
}
