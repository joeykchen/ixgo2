package engine

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine/plan"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestLeafRunWordsMatchesVM(t *testing.T) {
	cases := []struct {
		name string
		op   vm.ExecOpcode
		regs []vm.Word
		b    uint16
	}{
		{"add-immediate", vm.IAddImm, []vm.Word{vm.IntWord(9), 0, 0}, uint16(65533)},
		{"add", vm.IAdd, []vm.Word{vm.IntWord(9), vm.IntWord(3), 0}, 0},
		{"sub", vm.ISub, []vm.Word{vm.IntWord(9), vm.IntWord(3), 0}, 0},
		{"mul", vm.IMul, []vm.Word{vm.IntWord(9), vm.IntWord(3), 0}, 0},
		{"and", vm.And, []vm.Word{vm.IntWord(9), vm.IntWord(3), 0}, 0},
		{"or", vm.Or, []vm.Word{vm.IntWord(9), vm.IntWord(3), 0}, 0},
		{"xor", vm.Xor, []vm.Word{vm.IntWord(9), vm.IntWord(3), 0}, 0},
		{"and-not", vm.AndNot, []vm.Word{vm.IntWord(9), vm.IntWord(3), 0}, 0},
		{"float-add", vm.FAdd, []vm.Word{vm.FloatWord(9.5), vm.FloatWord(3.25), 0}, 0},
		{"float-sub", vm.FSub, []vm.Word{vm.FloatWord(9.5), vm.FloatWord(3.25), 0}, 0},
		{"float-mul", vm.FMul, []vm.Word{vm.FloatWord(9.5), vm.FloatWord(3.25), 0}, 0},
		{"float-div", vm.FDiv, []vm.Word{vm.FloatWord(9.5), vm.FloatWord(3.25), 0}, 0},
		{"int-min", vm.IMin, []vm.Word{vm.IntWord(9), vm.IntWord(3), 0}, 0},
		{"int-max", vm.IMax, []vm.Word{vm.IntWord(9), vm.IntWord(3), 0}, 0},
		{"uint-min", vm.UMin, []vm.Word{vm.IntWord(-1), vm.IntWord(3), 0}, 0},
		{"uint-max", vm.UMax, []vm.Word{vm.IntWord(-1), vm.IntWord(3), 0}, 0},
		{"float-min", vm.FMin, []vm.Word{vm.FloatWord(9.5), vm.FloatWord(3.25), 0}, 0},
		{"float-max", vm.FMax, []vm.Word{vm.FloatWord(9.5), vm.FloatWord(3.25), 0}, 0},
		{"int-eq", vm.IEq, []vm.Word{vm.IntWord(9), vm.IntWord(3), 0}, 0},
		{"int-ne", vm.INe, []vm.Word{vm.IntWord(9), vm.IntWord(3), 0}, 0},
		{"int-lt", vm.ILt, []vm.Word{vm.IntWord(9), vm.IntWord(3), 0}, 0},
		{"int-le", vm.ILe, []vm.Word{vm.IntWord(9), vm.IntWord(3), 0}, 0},
		{"int-gt", vm.IGt, []vm.Word{vm.IntWord(9), vm.IntWord(3), 0}, 0},
		{"int-ge", vm.IGe, []vm.Word{vm.IntWord(9), vm.IntWord(3), 0}, 0},
		{"float-eq", vm.FEq, []vm.Word{vm.FloatWord(9.5), vm.FloatWord(3.25), 0}, 0},
		{"float-ne", vm.FNe, []vm.Word{vm.FloatWord(9.5), vm.FloatWord(3.25), 0}, 0},
		{"float-lt", vm.FLt, []vm.Word{vm.FloatWord(9.5), vm.FloatWord(3.25), 0}, 0},
		{"float-le", vm.FLe, []vm.Word{vm.FloatWord(9.5), vm.FloatWord(3.25), 0}, 0},
		{"float-gt", vm.FGt, []vm.Word{vm.FloatWord(9.5), vm.FloatWord(3.25), 0}, 0},
		{"float-ge", vm.FGe, []vm.Word{vm.FloatWord(9.5), vm.FloatWord(3.25), 0}, 0},
		{"bool-eq", vm.BEq, []vm.Word{vm.BoolWord(true), vm.BoolWord(false), 0}, 0},
		{"bool-ne", vm.BNe, []vm.Word{vm.BoolWord(true), vm.BoolWord(false), 0}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := vm.Instruction{Op: tc.op, D: 2, A: 0, B: 1}
			if tc.op == vm.IAddImm {
				in.B = tc.b
			}
			want := append([]vm.Word(nil), tc.regs...)
			budget := 1
			vm.RunWords([]vm.Instruction{in}, want, 0, &budget, nil, nil, nil, nil)
			got := append([]vm.Word(nil), tc.regs...)
			(&leafPlan{Leaf: plan.Leaf{Ops: []vm.Instruction{in}, Result: 2}}).runWords(got)
			if got[2] != want[2] {
				t.Fatalf("result = %#v, want %#v", got[2], want[2])
			}
		})
	}
}

func TestLeafRunWordsMultiOpParity(t *testing.T) {
	code := []vm.Instruction{
		{Op: vm.FAdd, D: 2, A: 0, B: 1},
		{Op: vm.FMul, D: 3, A: 2, B: 1},
		{Op: vm.FSub, D: 4, A: 3, B: 0},
	}
	input := []vm.Word{vm.FloatWord(1.5), vm.FloatWord(2.25), 0, 0, 0}
	want := append([]vm.Word(nil), input...)
	budget := len(code)
	vm.RunWords(code, want, 0, &budget, nil, nil, nil, nil)
	got := append([]vm.Word(nil), input...)
	(&leafPlan{Leaf: plan.Leaf{Ops: code, Result: 4}}).runWords(got)
	if got[4] != want[4] {
		t.Fatalf("result = %#v, want %#v", got[4], want[4])
	}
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
		{"untagged", Fields{{I: 3}, {Kind: vm.FloatKind, I: 4}}, []Instruction{x, y, add}, 3, Integer, vm.IntKind, vm.Integer(7)},
		{"liveOperand", Fields{{I: 2}, storage.View(cell)}, []Instruction{x, y, add}, 3, Integer, vm.IntKind, vm.Integer(9)},
		{"comparison", Fields{{F: 3.5}, {F: 4}}, []Instruction{x, y, {Op: vm.FLt, D: 3, A: 1, B: 2}}, 3, Boolean, vm.FloatKind, vm.Boolean(true)},
		{"bool", Fields{{B: true}, {}}, []Instruction{x, y, {Op: vm.BNe, D: 3, A: 1, B: 2}}, 3, Boolean, vm.BoolKind, vm.Boolean(true)},
		{"mixed", Fields{{I: 3}, {I: 4}, {B: true}}, []Instruction{x, y,
			{Op: vm.ILt, D: 3, A: 1, B: 2}, {Op: vm.GetField, D: 4, B: 2}, {Op: vm.BEq, D: 5, A: 3, B: 4}}, 5, Boolean, 0, vm.Boolean(true)},
		{"unusedMath", Fields{{I: 1}, {I: 2}, {B: true}}, []Instruction{x, y, add, {Op: vm.GetField, D: 4, B: 2}}, 4, Boolean, 0, Slot{B: true}},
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
