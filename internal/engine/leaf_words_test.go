package engine

import (
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func checkLeafWords(t *testing.T, code []Instruction, result Reg, input []vm.Word) {
	t.Helper()
	want, got := slices.Clone(input), slices.Clone(input)
	left := len(code)
	if pc := vm.RunWordFrame(code, want, 0, &left, nil, nil, nil, nil, nil); pc != len(code) || left != 0 {
		t.Fatalf("reference stopped at pc %d with %d remaining", pc, left)
	}
	p := leafPlan{Leaf: plan.Leaf{Ops: code, Result: result}}
	if v := p.runWords(got); v != want[result] || !slices.Equal(got, want) {
		t.Fatalf("leaf returned %v with registers %v, want %v with %v", v, got, want[result], want)
	}
}

func TestLeafRunWordsMatchesVM(t *testing.T) {
	check := func(x, y vm.Word, ops ...Opcode) {
		for _, op := range ops {
			t.Run(OpcodeName(op), func(t *testing.T) {
				in := Instruction{Op: op, D: 2, B: 1}
				if op == vm.IAddImm {
					in.B = 0xfffd // -3
				}
				checkLeafWords(t, []Instruction{in}, 2, []vm.Word{x, y, 0})
			})
		}
	}
	check(vm.IntWord(9), vm.IntWord(3),
		vm.IAddImm, vm.IAdd, vm.ISub, vm.IMul, vm.And, vm.Or, vm.Xor, vm.AndNot,
		vm.IMin, vm.IMax, vm.IEq, vm.INe, vm.ILt, vm.ILe, vm.IGt, vm.IGe)
	check(vm.IntWord(-1), vm.IntWord(3), vm.UMin, vm.UMax)
	check(vm.FloatWord(9.5), vm.FloatWord(3.25),
		vm.FAdd, vm.FSub, vm.FMul, vm.FDiv, vm.FMin, vm.FMax,
		vm.FEq, vm.FNe, vm.FLt, vm.FLe, vm.FGt, vm.FGe)
	check(vm.BoolWord(true), vm.BoolWord(false), vm.BEq, vm.BNe)
}

func TestLeafRunWordsMultiOpParity(t *testing.T) {
	code := []vm.Instruction{
		{Op: vm.FAdd, D: 2, A: 0, B: 1},
		{Op: vm.FMul, D: 3, A: 2, B: 1},
		{Op: vm.FSub, D: 4, A: 3, B: 0},
	}
	input := []vm.Word{vm.FloatWord(1.5), vm.FloatWord(2.25), 0, 0, 0}
	checkLeafWords(t, code, 4, input)
}

func TestReceiverLeaves(t *testing.T) {
	cell := &storage.Scalar[int]{7}
	x := Instruction{Op: vm.GetField, D: 1}
	y := Instruction{Op: vm.GetField, D: 2, B: 1}
	add := Instruction{Op: vm.IAdd, D: 3, A: 1, B: 2}
	for _, tc := range []struct {
		name    string
		fields  Fields
		code    []Instruction
		result  Reg
		kind    Kind
		operand vm.Kind
		want    Slot
	}{
		{"view", Fields{storage.View(cell)}, []Instruction{x}, 1, Integer, 0, Slot{I: 7}},
		{"text", Fields{vm.Str("ok")}, []Instruction{x}, 1, Text, 0, vm.Str("ok")},
		{"untagged", Fields{{I: 3}, {I: 4}}, []Instruction{x, y, add}, 3, Integer, vm.IntKind, vm.Integer(7)},
		{"liveOperand", Fields{{I: 2}, storage.View(cell)}, []Instruction{x, y, add}, 3, Integer, vm.IntKind, vm.Integer(9)},
		{"comparison", Fields{vm.Number(3.5), vm.Number(4)}, []Instruction{x, y, {Op: vm.FLt, D: 3, A: 1, B: 2}}, 3, Boolean, vm.FloatKind, vm.Boolean(true)},
		{"bool", Fields{vm.Boolean(true), {}}, []Instruction{x, y, {Op: vm.BNe, D: 3, A: 1, B: 2}}, 3, Boolean, vm.BoolKind, vm.Boolean(true)},
		{"mixed", Fields{{I: 3}, {I: 4}, vm.Boolean(true)}, []Instruction{x, y,
			{Op: vm.ILt, D: 3, A: 1, B: 2}, {Op: vm.GetField, D: 4, B: 2}, {Op: vm.BEq, D: 5, A: 3, B: 4}}, 5, Boolean, 0, vm.Boolean(true)},
		{"unusedMath", Fields{{I: 1}, {I: 2}, vm.Boolean(true)}, []Instruction{x, y, add, {Op: vm.GetField, D: 4, B: 2}}, 4, Boolean, 0, vm.Boolean(true)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fn := &Function{FunctionCode: FunctionCode{
				Params: []Kind{Structure}, Results: []Kind{tc.kind}, Size: vm.LeafSlots,
				Code: append(tc.code, Instruction{Op: vm.Return, D: tc.result}), BodyEnd: Reg(len(tc.code) + 1),
			}}
			p := fn.planLeaf(nil)
			if p == nil || !p.Borrow || p.Getter != (len(tc.code) == 1) || p.FieldKind != tc.operand {
				t.Fatalf("unexpected receiver plan %+v", p)
			}
			args := []Slot{{X: tc.fields}}
			p.run(&args[0], fn, make([]Slot, fn.Size), args)
			if args[0] != tc.want {
				t.Fatalf("got %+v, want %+v", args[0], tc.want)
			}
		})
	}
}
