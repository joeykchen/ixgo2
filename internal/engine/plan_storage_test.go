package engine

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
)

func TestSparsePlanTables(t *testing.T) {
	var fn Function
	fn.Size = 2
	fn.Code = []Instruction{{Op: OpReturn}}
	fn.Literals = []Literal{{Index: 1, Val: Slot{Text: "other"}}}
	fn.planHostChains(nil, true)
	fn.splitLiterals()
	if fn.fusedCalls != nil || fn.initLits != nil {
		t.Fatal("allocated unused execution tables")
	}

	fn.Literals = append(fn.Literals, Literal{Val: Slot{Kind: vm.IntKind, I: 42}})
	fn.splitLiterals()
	var stack callStack
	stack.Regs = make([]Slot, fn.Size)
	stack.Push(&fn, 0, 0)
	if stack.Regs[0].I != 42 || stack.Regs[0].Kind != vm.IntKind || stack.Regs[1].Text != "other" {
		t.Fatal("lost a literal while initializing a mixed frame")
	}
}
