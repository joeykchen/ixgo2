package engine

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestSparsePlanTables(t *testing.T) {
	var fn Function
	fn.Code = []Instruction{{Op: OpReturn}}
	fn.Literals = []Literal{{Val: Slot{Text: "other"}}}
	fn.planHostChains(nil, true)
	splitLiterals([]*Function{&fn})
	if fn.fusedCalls != nil || fn.initLits != nil {
		t.Fatal("allocated unused execution tables")
	}
}

func TestLiteralPlanWindows(t *testing.T) {
	a := Literal{Index: 0, Val: vm.Integer(42)}
	b := Literal{Index: 1, Val: Slot{Text: "first"}}
	c := Literal{Index: 2, Val: Slot{Kind: vm.IntKind, I: 7, Text: "keep"}}
	d := Literal{Index: 3, Val: vm.Integer(-1)}
	tables := [][]Literal{{a, b, c, d}, {b, c}, {d}, {b, a, c}}
	funcs := make([]*Function, len(tables))
	for i, lits := range tables {
		funcs[i] = &Function{FunctionCode: FunctionCode{Size: 4, Literals: lits}}
	}
	splitLiterals(funcs)
	if funcs[1].initLits != nil {
		t.Fatal("planned a function without plain integers")
	}
	if init := funcs[0].initLits; init == nil || len(init.other) != 2 || &init.other[0] != &tables[0][1] {
		t.Fatal("copied contiguous literals")
	}
	for i, fn := range funcs {
		if init := fn.initLits; init != nil && (cap(init.ints) != len(init.ints) || cap(init.other) != len(init.other)) {
			t.Fatalf("function %d can append into adjacent storage", i)
		}
		var stack callStack
		stack.Regs = make([]Slot, fn.Size)
		stack.Push(fn, 0, 0)
		for _, l := range fn.Literals {
			if stack.Regs[l.Index] != l.Val {
				t.Fatalf("function %d lost literal %d", i, l.Index)
			}
		}
	}
}
