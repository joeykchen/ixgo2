package vm

// Integer branches take a register or a signed immediate as their right operand.
func (op ExecOpcode) jumpInt(x, y int) bool {
	switch op {
	case JumpIEq, JumpIEqImm:
		return x == y
	case JumpINe, JumpINeImm:
		return x != y
	case JumpILt, JumpILtImm:
		return x < y
	case JumpIGe, JumpIGeImm:
		return x >= y
	default:
		panic("invalid integer branch")
	}
}

// Negating the comparison preserves the unordered case for NaN.
func (op ExecOpcode) jumpFloat(x, y float64) bool {
	switch op {
	case JumpFEq, JumpFNe:
		return (x == y) == (op == JumpFEq)
	case JumpFLt, JumpFNotLt:
		return (x < y) == (op == JumpFLt)
	case JumpFLe, JumpFNotLe:
		return (x <= y) == (op == JumpFLe)
	default:
		panic("invalid floating-point branch")
	}
}

// Compare ordered operands directly so NaN stays unordered for all six operators.
func compare[T int | float64 | string](op ExecOpcode, x, y T) bool {
	switch op {
	case IEq, FEq, SEq:
		return x == y
	case INe, FNe, SNe:
		return x != y
	case ILt, FLt, SLt:
		return x < y
	case ILe, FLe, SLe:
		return x <= y
	case IGt, FGt, SGt:
		return x > y
	case IGe, FGe, SGe:
		return x >= y
	default:
		panic("invalid comparison")
	}
}
