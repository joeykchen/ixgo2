// Package plan analyzes register code at link time without depending on
// the engine's runtime objects, host bindings or frame representation.
package plan

import (
	"fmt"

	"github.com/joeykchen/ixgo2/internal/vm"
)

// LeafLimit includes the return after forwarding copies and fields.
const LeafLimit = 6
const LeafSlots = vm.LeafSlots

// Leaf separates field loads from arithmetic shared by word and value frames.
type Leaf struct {
	Fields, Ops []vm.Instruction
	Result      uint16
	Deref       bool    // a pointer field read, with fallback on foreign or nil pointers
	Borrow      bool    // a read-only record argument
	Getter      bool    // directly returns its sole projected field
	FieldKind   vm.Kind // shared operand type of receiver arithmetic
}

// Inputs identifies the values already defined on entry to a small call.
// Record parameters may be projected but opaque literals cannot.
type Inputs struct {
	from   [LeafSlots]uint16
	record [LeafSlots]bool
}

// Define seeds one known input. Sources are one-based so zero marks an
// uninitialized register.
func (args *Inputs) Define(r uint16, record bool) {
	args.from[r] = r + 1
	args.record[r] = record
}

// Match folds copies and repeated field projections. Arithmetic can reuse
// temporaries until a forwarded operand might still name an earlier value.
// Only an explicit diagnostic request pays for formatting a rejection.
func (args *Inputs) Match(code []vm.Instruction, reason *string) (Leaf, bool) {
	skip := func(msg string, n int) (Leaf, bool) {
		if reason != nil {
			*reason = fmt.Sprintf(msg, n)
		}
		return Leaf{}, false
	}
	n := len(code)
	if n == 0 || code[n-1].Op != vm.Return {
		return skip("expected return at pc %d", n-1)
	}
	ret := code[n-1]
	from := args.from
	var fields, ops [LeafLimit]vm.Instruction
	loads, nops := 0, 0
	forwarded := false
	for pc, in := range code[:n-1] {
		if in.Op == vm.GetField || isCopyOpcode(in.Op, vm.CopyBool) {
			forwarded = true
		} else if leafOperand(in.Op) == 0 {
			return skip("unsupported instruction at pc %d", pc)
		}
		if from[in.D] != 0 && (forwarded || args.from[in.D] != 0) {
			return skip("multiple writes to r%d", int(in.D))
		}
		if from[in.A] == 0 {
			return skip("unknown operand r%d", int(in.A))
		}
		in.A = from[in.A] - 1
		switch in.Op {
		case vm.CopyInt, vm.CopyFloat, vm.CopyBool, vm.Move:
			from[in.D] = in.A + 1
			continue
		case vm.GetField:
			if !args.record[in.A] {
				return skip("field access on non-parameter r%d", int(in.A))
			}
			for _, old := range fields[:loads] {
				if old.A == in.A && old.B == in.B {
					from[in.D] = old.D + 1
					break
				}
			}
			if from[in.D] != 0 {
				continue
			}
			fields[loads] = in
			loads++
		default:
			if in.Op != vm.IAddImm {
				if from[in.B] == 0 {
					return skip("unknown operand r%d", int(in.B))
				}
				in.B = from[in.B] - 1
			}
			ops[nops] = in
			nops++
		}
		from[in.D] = in.D + 1
		if loads+nops >= LeafLimit {
			return skip("more than %d instructions", LeafLimit)
		}
	}
	if from[ret.D] == 0 {
		return skip("unknown return register r%d", int(ret.D))
	}
	// Keep both lists in one allocation, with separate append limits.
	program := make([]vm.Instruction, loads+nops)
	copy(program, fields[:loads])
	copy(program[loads:], ops[:nops])
	return Leaf{Fields: program[:loads:loads], Ops: program[loads:], Result: from[ret.D] - 1}, true
}

// Only the final arithmetic result can be unpacked as the return value.
// A discarded expression may read fields of a different type.
func (l *Leaf) ReceiverOperands() vm.Kind {
	if len(l.Ops) == 0 || l.Ops[len(l.Ops)-1].D != l.Result {
		return 0
	}
	kind := leafOperand(l.Ops[0].Op)
	for _, in := range l.Ops[1:] {
		if leafOperand(in.Op) != kind {
			return 0
		}
	}
	return kind
}

func leafOperand(op vm.ExecOpcode) vm.Kind {
	switch op {
	case vm.IAddImm, vm.IAdd, vm.ISub, vm.IMul, vm.And, vm.Or, vm.Xor, vm.AndNot,
		vm.IMin, vm.IMax, vm.UMin, vm.UMax, vm.IEq, vm.INe, vm.ILt, vm.ILe, vm.IGt, vm.IGe:
		return vm.IntKind
	case vm.FAdd, vm.FSub, vm.FMul, vm.FDiv, vm.FMin, vm.FMax,
		vm.FEq, vm.FNe, vm.FLt, vm.FLe, vm.FGt, vm.FGe:
		return vm.FloatKind
	case vm.BEq, vm.BNe:
		return vm.BoolKind
	}
	return 0
}

// ReadReceiver accepts a bounded body whose only access to r0 is a
// projection. All paths return, and none can copy or expose the receiver.
func ReadReceiver(code []vm.Instruction) bool {
	end := len(code) - 1
	if end < 0 || code[end].Op != vm.Return {
		return false
	}
	return scan(code, 0, func(in vm.Instruction, pc int) bool {
		return receiverStep(in, pc, end)
	})
}

func receiverStep(in vm.Instruction, pc, end int) bool {
	switch in.Op {
	case vm.Return:
		return in.D != 0
	case vm.GetField:
		return in.A == 0 && in.D != 0
	default:
		return registerStep(in, pc, end, 0)
	}
}

// RegisterLoop accepts only non-faulting register instructions and forward
// branches within the body. No path can outlive the budget or see the iterator.
func RegisterLoop(code []vm.Instruction, start int, iter uint16) bool {
	return scan(code, start, func(in vm.Instruction, pc int) bool {
		return registerStep(in, pc, len(code), iter)
	})
}

func scan(code []vm.Instruction, start int, step func(vm.Instruction, int) bool) bool {
	for pc := start; pc < len(code); pc++ {
		if !step(code[pc], pc) {
			return false
		}
	}
	return true
}

// Last is the last legal branch destination. A loop may jump past the
// body, whereas a method must reach a return within it.
func registerStep(in vm.Instruction, pc, last int, hidden uint16) bool {
	if in.Op.IsJump() {
		if !forwardBranch(in.D, pc, last) {
			return false
		}
	} else if in.D == hidden || !LocalValue(in.Op) {
		return false
	}
	used := false
	in.RegisterEffects(func(src uint16) { used = used || src == hidden })
	return !used
}

func forwardBranch(dst uint16, pc, end int) bool {
	return int(dst) > pc && int(dst) <= end
}

// LocalValue accepts only straight-line operations on registers that cannot fault.
func LocalValue(op vm.ExecOpcode) bool {
	if isCopyOpcode(op, vm.CopyBool) {
		return true
	}
	switch op {
	case vm.Zero, vm.I2F, vm.F2I, vm.Not, vm.INeg, vm.FNeg, vm.Inv,
		vm.SMin, vm.SMax, vm.SEq, vm.SNe, vm.SLt, vm.SLe, vm.SGt, vm.SGe:
		return true
	}
	return leafOperand(op) != 0
}
