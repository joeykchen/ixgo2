package plan

import (
	"slices"
	"testing"

	"github.com/goplus/ixgo2/internal/vm"
)

func TestLeafProjection(t *testing.T) {
	var inputs Inputs
	inputs.Define(0, true)
	code := []vm.Instruction{
		{Op: vm.Move, D: 1, A: 0},
		{Op: vm.GetField, D: 2, A: 0, B: 7},
		{Op: vm.GetField, D: 3, A: 1, B: 7},
		{Op: vm.IAdd, D: 4, A: 2, B: 3},
		{Op: vm.CopyInt, D: 5, A: 4},
		{Op: vm.Return, D: 5},
	}
	p, ok := inputs.Match(code, nil)
	if !ok || p.Result != 4 || !slices.Equal(p.Fields, code[1:2]) || len(p.Ops) != 1 || p.Ops[0].B != 2 {
		t.Fatal(p)
	}
	if code[3].B != 3 || cap(p.Fields) != len(p.Fields) {
		t.Fatal("aliased code or instruction windows")
	}
	code[1].D = 1
	var reason string
	if _, ok = inputs.Match(code, &reason); ok || reason != "multiple writes to r1" {
		t.Fatal(reason)
	}
}

func TestMixedCallCycle(t *testing.T) {
	calls := make(Callers, 3)
	var frames [3]Frame
	for i, code := range [][]vm.Instruction{
		{{Op: vm.Call, A: 1}, {Op: vm.Call, A: 1}},
		{{Op: vm.Call, A: 0}, {Op: vm.Call, A: 2}},
		{{Op: vm.Host, A: 7}},
	} {
		layout, callee := calls.Scan(uint16(i), code, 0, func(vm.Instruction) bool { return false })
		if callee != []int{1, -1, -1}[i] {
			t.Fatal(i, callee)
		}
		frames[i] = layout
	}
	calls.Propagate([]uint16{2}, func(id uint16) *Frame { return &frames[id] })
	if frames != [3]Frame{{Cause: SlotCallee, Index: 1}, {Cause: SlotCallee, Index: 2}, {Cause: SlotHost, Index: 7}} {
		t.Fatal(frames)
	}
}

func TestGuardMoves(t *testing.T) {
	code := []vm.Instruction{{Op: vm.Move, D: 2, A: 0}, {Op: vm.CopyInt, D: 3, A: 1}, {Op: vm.Call, B: 2}}
	for _, tc := range []struct {
		target     int
		live, recv uint16
		count      int
	}{
		{0, 1, 0, 2}, // start of the fused window
		{1, 1, 2, 1}, // jump into the middle
		{2, 1, 2, 0}, // jump directly to the call
		{0, 3, 2, 0}, // destination still live
	} {
		targets := make([]bool, len(code))
		targets[tc.target] = true
		recv, n := GuardMoves(code, targets, 2, func(r uint16) bool { return r != tc.live })
		if recv != tc.recv || n != tc.count {
			t.Errorf("%+v got r%d, %d moves", tc, recv, n)
		}
	}
}

func TestLeafRejectsUnavailableInputs(t *testing.T) {
	var inputs Inputs
	inputs.Define(0, false)
	for _, code := range [][]vm.Instruction{
		{{Op: vm.Move, D: 1, A: 2}, {Op: vm.Return, D: 1}},
		{{Op: vm.IAdd, D: 1, A: 0, B: 2}, {Op: vm.Return, D: 1}},
		{{Op: vm.GetField, D: 1, A: 0}, {Op: vm.Return, D: 1}},
		{{Op: vm.Return, D: 2}},
	} {
		if _, ok := inputs.Match(code, nil); ok {
			t.Fatal("accepted", code)
		}
	}
}

func TestFixedWindow(t *testing.T) {
	w := Window{Size: 3, Params: 1}
	w.Fixed.Add(1)
	code := []vm.Instruction{{Op: vm.CopyInt, D: 1, A: 0}}
	if _, ok := w.Reuse(code, func(in vm.Instruction) (vm.Writes, bool, bool) {
		return vm.Writes{First: in.D, Full: 1}, false, true
	}, nil); ok {
		t.Fatal("write to a captured cell cannot reuse the window")
	}
}
