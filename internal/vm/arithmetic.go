package vm

// Publish the post-instruction state before an operation can panic.
// A caller that only needs the result may omit faultPC.
func saveFault(pc, left int, faultPC, budget *int) {
	if faultPC != nil {
		*faultPC, *budget = pc, left
	}
}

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
