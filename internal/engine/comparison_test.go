package engine

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func comparisonLoop() *Function {
	p := &EqualPlan{Dst: 2, Left: 0, Right: 1, Kind: Structure, Fields: []KeyField{{Kind: Integer}}, Equal: true}
	return &Function{FunctionCode: FunctionCode{
		Size:       5,
		Operations: []operation{MakeOperation(p)},
		Code: []Instruction{
			{Op: vm.Zero, D: 4},
			{Op: OpBuiltin, D: 2},
			{Op: vm.False, A: 2, D: 4},
			{Op: vm.IAddImm, D: 4, A: 4, B: 1},
			{Op: vm.NextImm, A: 3, D: 1, B: 4},
			{Op: OpReturn, D: 4},
		},
	}}
}

func TestComparisonLoopGuards(t *testing.T) {
	for name, mutate := range map[string]func(*Function){
		"entry":    func(fn *Function) { fn.Code[0] = Instruction{Op: vm.Jump, D: 4} },
		"capture":  func(fn *Function) { fn.Captures = []Capture{{Dst: 1}} },
		"shared":   func(fn *Function) { fn.Params = []Kind{Integers} },
		"global":   func(fn *Function) { fn.Code[0] = Instruction{Op: vm.Load} },
		"counter":  func(fn *Function) { fn.Code[4].A = 2 },
		"operand":  func(fn *Function) { fn.Code[3].D = 0 },
		"result":   func(fn *Function) { fn.Code[3].D = 2 },
		"backedge": func(fn *Function) { fn.Code[2].D = 1 },
		"alias":    func(fn *Function) { fn.Code[3] = Instruction{Op: OpWriteCell} },
	} {
		fn := comparisonLoop()
		mutate(fn)
		fn.planComparisons()
		if fn.Exec != nil {
			t.Errorf("%s: accepted unproven comparison", name)
		}
	}
}

func TestComparisonAfterBudgetStop(t *testing.T) {
	fn := comparisonLoop()
	fn.planComparisons()
	if fn.ExecutionCode()[4].Op != opInvariantNext || fn.Code[4].Op != vm.NextImm {
		t.Fatal("expected a separate execution plan")
	}
	var f Func
	f.state.Instance = &Instance{elideReady: true}
	x := Fields{{I: 2}}
	f.state.Regs = []Slot{{X: x}, {X: Fields{{I: 2}}}, {}, {}, {}}
	f.state.Push(fn, 0, 0)
	step := func(budget, pc int) {
		t.Helper()
		if err := ExecuteBatch(&f, &budget, nil, nil); err != ErrBudget || budget != 0 || f.state.Frames[0].PC != pc {
			t.Fatalf("got %v at pc %d, remaining %d, want stop at pc %d", err, f.state.Frames[0].PC, budget, pc)
		}
	}
	step(4, 4)
	x[0].I++
	step(2, 2)
	if f.state.Regs[2].Bool() {
		t.Fatal("reused an earlier batch's result")
	}
}
