package plan

import (
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/vm"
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

func TestLeafTemporaryReuse(t *testing.T) {
	var inputs Inputs
	inputs.Define(0, false)
	code := []vm.Instruction{
		{Op: vm.IMul, D: 1},
		{Op: vm.IAdd, D: 2, A: 1},
		{Op: vm.ISub, D: 1, A: 2},
		{Op: vm.Return, D: 1},
	}
	if p, ok := inputs.Match(code, nil); !ok || !slices.Equal(p.Ops, code[:3]) || p.Result != 1 {
		t.Fatal(p)
	}
	code[1] = vm.Instruction{Op: vm.CopyInt, D: 2, A: 1}
	code[3].D = 2
	if _, ok := inputs.Match(code, nil); ok {
		t.Fatal("reused a temporary whose old value was forwarded to the result")
	}
}

func TestMixedCallCycle(t *testing.T) {
	calls := make(Callers, 3)
	var frames [3]Frame
	for i, code := range [][]vm.Instruction{
		{{Op: vm.Call, A: 1}, {Op: vm.Call, A: 1}},
		{{Op: vm.Call, A: 0}, {Op: vm.Call, A: 2}, {Op: vm.Call, A: 0}, {Op: vm.Call, A: 1}, {Op: vm.Call, A: 2}},
		{{Op: vm.Host, A: 7}},
	} {
		layout, callee := calls.Scan(uint16(i), code, 0, func(vm.Instruction) bool { return false })
		if callee != []int{1, -1, -1}[i] {
			t.Fatal(i, callee)
		}
		frames[i] = layout
	}
	// Repeated and interleaved calls contribute one edge per caller.
	// Self calls affect target selection but need no propagation edge.
	for id, want := range [][]uint16{{1}, {0}, {1}} {
		if !slices.Equal(calls[id], want) {
			t.Errorf("callers of %d = %v, want %v", id, calls[id], want)
		}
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
	code[1].Op = vm.Invalid
	if _, n := GuardMoves(code, make([]bool, len(code)), 2, func(uint16) bool { return true }); n != 0 {
		t.Fatal("skipped an invalid instruction")
	}
}

func TestLeafRejectsUnavailableInputs(t *testing.T) {
	if vm.Invalid.LocalValue() {
		t.Fatal("classified an invalid opcode as a local value")
	}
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

func (a *ReuseAnalysis) decodeVM(in vm.Instruction) (vm.Writes, bool, bool) {
	w, ok := in.RegisterEffects(a.Read)
	return w, in.Op == vm.Jump, ok
}

func TestFixedWindow(t *testing.T) {
	w := Window{Size: 3, Params: 1}
	w.Fixed.Add(1)
	code := []vm.Instruction{{Op: vm.CopyInt, D: 1, A: 0}}
	var reuse ReuseAnalysis
	if _, ok := reuse.Analyze(w, code, reuse.decodeVM); ok {
		t.Fatal("write to a captured cell cannot reuse the window")
	}
}

func TestReuseJoin(t *testing.T) {
	// The fallthrough path assigns r1. The back edge reaches pc 2 without
	// that write. The unreachable loop's partial write still resets r4,
	// but its read of r3 does not count.
	code := []vm.Instruction{
		{Op: vm.True, D: 4},
		{Op: vm.Move, D: 1},
		{Op: vm.Move, D: 2, A: 1},
		{Op: vm.Jump, D: 0},
		{Op: vm.Jump, D: 2},
		{Op: vm.Next, A: 4, B: 3},
	}
	var reuse ReuseAnalysis
	regs, ok := reuse.Analyze(Window{Size: 5, Params: 1}, code, reuse.decodeVM)
	if !ok || !slices.Equal(regs, []uint16{1, 4}) {
		t.Fatalf("reset %v, reusable %v", regs, ok)
	}
}

func TestReuseAnalysisResetsReachability(t *testing.T) {
	var reuse ReuseAnalysis
	frame := Window{Size: 3, Params: 1}
	code := make([]vm.Instruction, 3*len(reuse.small))
	for i := range code {
		code[i].Op = vm.Move
	}
	code[1].A, code[2].A = 1, 2
	if _, ok := reuse.Analyze(frame, code, reuse.decodeVM); !ok || reuse.large != nil {
		t.Fatal("straight-line code should reuse a frame without a flow table")
	}
	// Grow twice, then revisit shorter functions with different exit points.
	for _, n := range []int{4, len(reuse.small) + 2, len(code), 4, len(code) - 1, 5, len(code)} {
		skip := n == 4 || n == len(code)-1
		code[0] = vm.Instruction{Op: vm.True, D: uint16(n - 1)}
		if skip {
			code[0].Op = vm.Jump
		}
		regs, ok := reuse.Analyze(frame, code[:n], reuse.decodeVM)
		if !ok || skip && len(regs) != 0 || !skip && !slices.Equal(regs, []uint16{1, 2}) {
			t.Fatalf("length %d: reset %v, reusable %v", n, regs, ok)
		}
	}
}

func TestWrappedArgument(t *testing.T) {
	code := []vm.Instruction{
		{Op: vm.Move, D: 5, A: 9}, {Op: vm.CopyInt, D: 6, A: 2}, {Op: vm.Call, B: 4},
	}
	if end := CopyCall(code, 0); end != 2 || CopyCall(code, 2) != 2 || CopyCall(code[:2], 0) != -1 {
		t.Fatal("unexpected call window", end)
	}
	if CopyCall(append([]vm.Instruction{{}}, code...), 0) != -1 {
		t.Fatal("skipped an invalid instruction")
	}
	if CopyCall(code, -1) != -1 {
		t.Fatal("accepted a negative program counter")
	}
	literal := func(r uint16) bool { return r == 2 }
	if pos, ok := WrappedArgument(4, 3, 9, code[:2], literal); !ok || pos != 1 {
		t.Fatal(pos, ok)
	}
	if pos, ok := WrappedArgument(4, 3, 6, nil, nil); !ok || pos != 2 {
		t.Fatal(pos, ok)
	}
	for _, tc := range []struct {
		count int
		raw   uint16
		moves []vm.Instruction
	}{
		{3, 5, nil}, {3, 8, code[:2]}, {2, 9, code[:2]}, {1, 9, code[:2]}, {LeafSlots + 1, 20, nil},
	} {
		if _, ok := WrappedArgument(4, tc.count, tc.raw, tc.moves, literal); ok {
			t.Fatal("accepted", tc)
		}
	}
	code[1].A = 3
	if _, ok := WrappedArgument(4, 3, 9, code[:2], literal); ok {
		t.Fatal("accepted nonliteral argument")
	}
	code[1].Op = vm.IAdd
	if CopyCall(code, 0) != -1 {
		t.Fatal("skipped an arithmetic operation")
	}
}

func TestFieldPath(t *testing.T) {
	code := []vm.Instruction{
		{Op: vm.Move, D: 1}, {Op: vm.FieldAddr, D: 2, A: 1, B: 3}, {Op: vm.ReadRef, D: 3, A: 2, B: 1},
		{Op: vm.GetField, D: 4, A: 3, B: 0}, {Op: vm.ReadRef, D: 5, A: 4},
	}
	path, reg, pc := FieldPath(code, 0)
	if !slices.Equal(path, []uint16{3, 1, 1}) || reg != 4 || pc != 4 {
		t.Fatal(path, reg, pc)
	}
	code[2].A = 0
	if path, _, pc = FieldPath(code, 0); !slices.Equal(path, []uint16{3}) || pc != 2 {
		t.Fatal(path, pc)
	}
}

func TestReadReceiverIsolation(t *testing.T) {
	code := []vm.Instruction{
		{Op: vm.JumpIEqImm, A: 1, D: 2},
		{Op: vm.Return, D: 1},
		{Op: vm.GetField, D: 2, A: 0},
		{Op: vm.Return, D: 2},
	}
	if !ReadReceiver(code) {
		t.Fatal("rejected conditional field load")
	}
	for _, bad := range []vm.Instruction{
		{Op: vm.GetField, D: 0}, {Op: vm.GetField, A: 1, D: 2},
		{Op: vm.Return, D: 0}, {Op: vm.Move, A: 0, D: 1}, {Op: vm.Move, A: 1, D: 2, B: 1},
		{Op: vm.Jump, D: 1}, {Op: vm.Jump, D: 4}, {Op: vm.JumpIEq, A: 1, B: 0, D: 3},
		{Op: vm.Call}, {Op: vm.WriteRef}, {Op: vm.FieldAddr}, {Op: vm.IDiv, D: 2, A: 1, B: 1},
	} {
		code[2] = bad
		if ReadReceiver(code) {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestForwardedCall(t *testing.T) {
	code := []vm.Instruction{{Op: vm.Move, D: 3, A: 1}, {Op: vm.CopyInt, D: 4, A: 3}, {Op: vm.Call, B: 4}, {Op: vm.Return}}
	for _, end := range []uint16{3, 4} {
		body := ReturningBody(code, end)
		if !slices.Equal(body, code) {
			t.Fatal(body)
		}
		forwarding := body[:len(body)-1]
		if call, ok := ForwardedCall(forwarding, 1, vm.CopyBool); !ok || call != code[2] {
			t.Fatal(call, ok)
		}
		if _, ok := ForwardedCall(forwarding, 1, vm.Move); ok {
			t.Fatal("forwarded a closure through a typed copy")
		}
	}
	for _, op := range []vm.ExecOpcode{vm.Invalid, vm.IAdd} {
		code[1].Op = op
		if _, ok := ForwardedCall(code[:3], 1, vm.CopyBool); ok {
			t.Errorf("forwarded an argument through opcode %d", op)
		}
	}
	code[1].Op, code[1].A = vm.CopyInt, 2
	if _, ok := ForwardedCall(code[:3], 1, vm.CopyBool); ok {
		t.Fatal("forwarded an unrelated argument")
	}
}

func TestReturnBranch(t *testing.T) {
	code := []vm.Instruction{{Op: vm.ReadRef, D: 1}, {Op: vm.False, D: 3, A: 1}, {Op: vm.Return}, {Op: vm.Call}}
	if when, ok := ReturnBranch(code, 0); !ok || !when {
		t.Fatal("missed fallthrough return")
	}
	code[2], code[3] = code[3], code[2]
	if when, ok := ReturnBranch(code, 0); !ok || when {
		t.Fatal("missed taken return")
	}
	code[1].A = 0
	if _, ok := ReturnBranch(code, 0); ok {
		t.Fatal("branch tests another register")
	}
	code[1].A, code[1].D = 1, uint16(len(code))
	if _, ok := ReturnBranch(code, 0); ok {
		t.Fatal("accepted an out-of-range branch")
	}
	if _, ok := ReturnBranch(code, -1); ok {
		t.Fatal("accepted a negative program counter")
	}
}
