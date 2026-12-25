package vm

// Both frame layouts publish their PC and budget before these operations.
// Keep Go's native panics for zero divisors and negative shift counts.
func (op ExecOpcode) checkedInt(x, y int) int {
	switch op {
	case IDiv:
		return x / y
	case IRem:
		return x % y
	case Shl:
		return x << y
	case Shr:
		return x >> y
	default:
		panic("invalid integer operation")
	}
}

// Both projected leaves and ordinary frames round before the next instruction.
func (op ExecOpcode) floatResult(x, y float64) float64 {
	switch op {
	case FMul:
		return x * y
	case FAdd:
		return x + y
	case FSub:
		return x - y
	case FDiv:
		return x / y
	default:
		panic("invalid float operation")
	}
}
