package vm

import (
	"slices"
	"testing"
)

// The first path reaches the exit with both registers set. The back
// edge later supplies a path without register 1, forcing a second pass.
func TestAssignmentJoin(t *testing.T) {
	steps := []AssignmentStep{
		{Target: 4},
		{Dst: 1, Width: 1, Target: -1},
		{Target: -1},
		{Target: -1, Stop: true},
		{Target: 2, Stop: true},
		{Target: -1},
	}
	var inputs RegisterSet
	inputs.Add(0)
	AnalyzeAssignments(steps, inputs)
	if !steps[3].Reached || !steps[3].In.Has(0) || steps[3].In.Has(1) || steps[5].Reached {
		t.Fatal("incorrect assignment at branch join", steps)
	}
}

// The back edge revisits the branch before the other path reads a value.
// A full overwrite on that path makes the incoming value dead.
func TestDeadAfter(t *testing.T) {
	for _, join := range []int{2, 63, 64, 255, 256} {
		for _, overwrite := range []bool{false, true} {
			dead := DeadAfter(join+2, 0, func(pc int) (target int, stop, live bool) {
				switch pc {
				case 0:
					return join, false, false
				case 1:
					return 0, true, false
				}
				return -1, overwrite, pc > join
			})
			if dead != overwrite {
				t.Errorf("join=%d overwrite=%v: dead=%v", join, overwrite, dead)
			}
		}
	}
}

func TestOpcodeOperands(t *testing.T) {
	for op := Invalid; op < Extension; op++ {
		if op.IsCopy() != (op == Move || op == CopyInt || op == CopyFloat || op == CopyBool) {
			t.Errorf("opcode %d: unexpected copy classification", op)
		}
		if op.HasImmediate() != (op == IAddImm || op == NextImm || JumpIEqImm <= op && op <= JumpIGeImm) {
			t.Errorf("opcode %d: unexpected immediate operand", op)
		}
		if op.HasRegisterB() != (JumpIEq <= op && op <= JumpFNotLe || op == Next || IAdd <= op && op <= BNe) {
			t.Errorf("opcode %d: unexpected register operand", op)
		}
		if op.RegisterOnly() != (Move <= op && op <= Zero) {
			t.Errorf("opcode %d: unexpected frame access", op)
		}
		if op.IsJump() != (Jump <= op && op <= Next) {
			t.Errorf("opcode %d: unexpected branch operand", op)
		}
	}
}

// A, B and D can name different kinds of locations in the same function.
// Copies read the hinted source only on the fused path.
func TestInstructionFlow(t *testing.T) {
	for _, tc := range []struct {
		in     Instruction
		reads  []uint16
		writes Writes
		target int
	}{
		{Instruction{Op: Load, D: 1, A: 4}, nil, Writes{First: 1, Full: 1}, -1},
		{Instruction{Op: Store, D: 4, A: 1}, []uint16{1}, Writes{}, -1},
		{Instruction{Op: IAddImm, D: 0, A: 1, B: 0xffff}, []uint16{1}, Writes{Full: 1}, -1},
		{Instruction{Op: NextImm, D: 6, A: 1, B: 0xffff}, []uint16{1}, Writes{First: 1, Partial: 1}, 6},
		{Instruction{Op: JumpILt, D: 6, A: 1, B: 2}, []uint16{1, 2}, Writes{}, 6},
		{Instruction{Op: CopyInt, D: 0, A: 1, B: 3}, []uint16{1, 2}, Writes{Full: 1}, 2},
	} {
		var reads []uint16
		writes, ok := tc.in.RegisterEffects(func(r uint16) { reads = append(reads, r) })
		target := tc.in.BranchTarget(0)
		if !ok || !tc.in.ValidOperands(3, 5, 7) || !slices.Equal(reads, tc.reads) || writes != tc.writes || target != tc.target {
			t.Errorf("%+v: reads %v, writes %+v, target %d", tc.in, reads, writes, target)
		}
	}
}
