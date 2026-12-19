package plan

import "github.com/joeykchen/ixgo2/internal/vm"

// CopyCall returns the direct call following zero or more argument copies.
func CopyCall(code []vm.Instruction, pc int) int {
	for pc < len(code) && code[pc].Op <= vm.CopyBool {
		pc++
	}
	if pc < len(code) && code[pc].Op == vm.Call {
		return pc
	}
	return -1
}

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
