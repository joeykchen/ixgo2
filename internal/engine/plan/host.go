package plan

import "github.com/joeykchen/ixgo2/internal/vm"

// CopyCall returns the direct call following zero or more argument copies.
func CopyCall(code []vm.Instruction, pc int) int {
	pc = copyEnd(code, pc, vm.CopyBool)
	if call, ok := instructionAt(code, pc); ok && call.Op == vm.Call {
		return pc
	}
	return -1
}

func copyEnd(code []vm.Instruction, pc int, last vm.ExecOpcode) int {
	for pc >= 0 && pc < len(code) && isCopyOpcode(code[pc].Op, last) {
		pc++
	}
	return pc
}

func isCopyOpcode(op, last vm.ExecOpcode) bool { return vm.Move <= op && op <= last }

// WrappedArgument traces the end of a private argument window back to the
// wrapper. Only scalar literals may follow it. These cannot match a record
// assertion or cause a fault during argument evaluation.
func WrappedArgument(base uint16, count int, raw uint16, moves []vm.Instruction, literal func(uint16) bool) (int, bool) {
	if count > LeafSlots {
		return 0, false
	}
	if len(moves) == 0 {
		return count - 1, count > 0 && raw == base+uint16(count-1)
	}
	start := count - len(moves)
	if count < 2 || start < 0 || moves[0].A != raw {
		return 0, false
	}
	for j, m := range moves {
		if m.D != base+uint16(start+j) || j > 0 && !literal(m.A) {
			return 0, false
		}
	}
	return start, true
}

// FieldPath follows a pointer receiver through a single dereference and
// subsequent value projections. Field indices in the path are one-based.
func FieldPath(code []vm.Instruction, pc int) (path []uint16, src uint16, next int) {
	addr := true
	for pc < len(code) {
		in := code[pc]
		if in.A != src {
			break
		}
		switch {
		case addr && in.Op == vm.FieldAddr:
			path = append(path, in.B)
		case addr && in.Op == vm.ReadRef:
			if in.B != 0 {
				path = append(path, in.B)
			}
			addr = false
		case !addr && in.Op == vm.GetField:
			path = append(path, in.B+1)
		case in.Op == vm.Move:
		default:
			return path, src, pc
		}
		pc++
		src = in.D
	}
	return path, src, pc
}

// ReturningBody includes the implicit return of a procedure when present.
func ReturningBody(code []vm.Instruction, end uint16) []vm.Instruction {
	body, ok := instructionWindow(code, end)
	if !ok {
		return nil
	}
	if len(body) > 0 && body[len(body)-1].Op == vm.Return {
		return body
	}
	if next, ok := instructionAt(code, len(body)); ok && next.Op == vm.Return {
		return code[:len(body)+1]
	}
	return nil
}

func instructionWindow(code []vm.Instruction, end uint16) ([]vm.Instruction, bool) {
	n := int(end)
	if n > len(code) {
		return nil, false
	}
	return code[:n], true
}

func instructionAt(code []vm.Instruction, index int) (vm.Instruction, bool) {
	if index < 0 || index >= len(code) {
		return vm.Instruction{}, false
	}
	return code[index], true
}

// ForwardedCall matches an argument copied through consecutive registers
// into a direct call. A closure may only move, while a scalar may be typed.
func ForwardedCall(code []vm.Instruction, arg uint16, lastCopy vm.ExecOpcode) (vm.Instruction, bool) {
	if len(code) == 0 {
		return vm.Instruction{}, false
	}
	var ok bool
	arg, ok = forwardCopies(code[:len(code)-1], arg, lastCopy)
	if !ok {
		return vm.Instruction{}, false
	}
	call, ok := instructionAt(code, len(code)-1)
	return call, ok && call.Op == vm.Call && call.B == arg
}

func forwardCopies(code []vm.Instruction, arg uint16, lastCopy vm.ExecOpcode) (uint16, bool) {
	if copyEnd(code, 0, lastCopy) != len(code) {
		return 0, false
	}
	for _, in := range code {
		if in.A != arg {
			return 0, false
		}
		arg = in.D
	}
	return arg, true
}

// ReturnBranch identifies the boolean value that returns immediately after
// a read. The return can be either the branch target or the fallthrough.
func ReturnBranch(code []vm.Instruction, pc int) (when, ok bool) {
	if pc < 0 || pc+1 >= len(code) {
		return false, false
	}
	branch := code[pc+1]
	if branch.Op != vm.True && branch.Op != vm.False || branch.A != code[pc].D {
		return false, false
	}
	target, ok := instructionAt(code, int(branch.D))
	if !ok {
		return false, false
	}
	if target.Op == vm.Return {
		return branch.Op == vm.True, true
	}
	next, ok := instructionAt(code, pc+2)
	return branch.Op == vm.False, ok && next.Op == vm.Return
}
