package memo

import (
	"math"

	"github.com/joeykchen/ixgo2/internal/vm"
)

// Integer updates represent x*scale+offset or (x&mask)^bits. Floating
// additions store a magnitude bound and the exact signed increment.
type Transform [2]vm.Word

type Mode uint8

const (
	None Mode = iota
	Affine
	Bitwise
	FloatSum
	Snapshot
)

const (
	floatOverflow = 1<<53 + 1 // saturated bound, ineligible for either width
	allBits       = ^vm.Word(0)
)

// Planning and replay decode the same operand. An immediate offset can be
// negative or coincide with a live register index.
func transformFor(op vm.ExecOpcode, operand uint16, regs []vm.Value) (Transform, Mode) {
	switch op {
	case vm.IAddImm:
		return Transform{1, vm.IntWord(vm.Immediate(operand))}, Affine
	case vm.INeg:
		return Transform{allBits, 0}, Affine
	case vm.Inv:
		return Transform{allBits, allBits}, Bitwise
	case vm.FAdd, vm.FSub:
		step := regs[operand].Float()
		if op == vm.FSub {
			step = -step
		}
		magnitude := math.Abs(step)
		if magnitude > 1<<53 || math.Trunc(step) != step {
			return Transform{floatOverflow, 0}, FloatSum
		}
		// Charge even a zero increment. Adding +0 can change negative zero.
		return Transform{max(1, vm.Word(magnitude)), vm.Word(int64(step))}, FloatSum
	}
	x := vm.IntWord(regs[operand].I)
	switch op {
	case vm.IAdd:
		return Transform{1, x}, Affine
	case vm.ISub:
		return Transform{1, -x}, Affine
	case vm.IMul:
		return Transform{x, 0}, Affine
	case vm.Shl:
		// The VM already checked the shift count when executing the store.
		return Transform{1 << x, 0}, Affine
	case vm.And:
		return Transform{x, 0}, Bitwise
	case vm.AndNot:
		return Transform{^x, 0}, Bitwise
	case vm.Or:
		// Clear the operand's set bits before toggling them on.
		return Transform{^x, x}, Bitwise
	case vm.Xor:
		return Transform{allBits, x}, Bitwise
	}
	return Transform{}, None
}

func (mode Mode) Identity() Transform {
	if mode == FloatSum {
		return Transform{}
	}
	if mode == Bitwise {
		return Transform{allBits, 0}
	}
	return Transform{1, 0}
}

func (mode Mode) Apply(t Transform, x vm.Word) vm.Word {
	if mode == Bitwise {
		return (x & t[0]) ^ t[1]
	}
	return x*t[0] + t[1]
}

// Compose in execution order. Each field has a single proven operation
// family, shared by single-target updates and mixed receiver snapshots.
func (prev *Transform) Then(mode Mode, next Transform) {
	switch mode {
	case FloatSum:
		prev[0] = min(prev[0]+next[0], floatOverflow)
		prev[1] += next[1]
	case Bitwise:
		*prev = Transform{prev[0] & next[0], mode.Apply(next, prev[1])}
	default:
		*prev = Transform{prev[0] * next[0], prev[1]*next[0] + next[1]}
	}
}

// Every intermediate value must be an exactly representable integer.
// Bounding the sum of absolute increments also covers cancellation.
// Compare against the remaining room, since adding the bounds as
// floats could itself round down at the precision boundary.
func (t Transform) ExactSum(x float64, precision uint) (float64, bool) {
	limit := vm.Word(1) << precision
	bound := t[0]
	if bound > limit || math.Abs(x) > float64(limit-bound) || x != math.Trunc(x) || x == 0 && math.Signbit(x) {
		return 0, false
	}
	return x + float64(int64(t[1])), true
}
