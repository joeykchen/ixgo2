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
