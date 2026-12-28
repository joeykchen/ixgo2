package vm

// Paired instructions use the same predicate with opposite polarity.
// Negating the result preserves unordered comparisons with NaN.
func (op ExecOpcode) matches(positive ExecOpcode, result bool) bool {
	return (op == positive) == result
}

func (op ExecOpcode) jumpFloat(x, y float64) bool {
	switch op {
	case JumpFEq, JumpFNe:
		return op.matches(JumpFEq, x == y)
	case JumpFLt, JumpFNotLt:
		return op.matches(JumpFLt, x < y)
	case JumpFLe, JumpFNotLe:
		return op.matches(JumpFLe, x <= y)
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

// compareWords applies the typed comparison encoded by an opcode to scalar words.
// Keeping the dispatch here lets projected leaves and word frames share the same
// unordered floating-point behavior.
func compareWords(op ExecOpcode, x, y Word) bool {
	switch op {
	case IEq, INe, ILt, ILe, IGt, IGe:
		return compare(op, x.Int(), y.Int())
	case FEq, FNe, FLt, FLe, FGt, FGe:
		return compare(op, x.Float(), y.Float())
	default:
		panic("invalid word comparison")
	}
}

// compareBools keeps equality and inequality opcodes aligned across frame types.
func compareBools(op ExecOpcode, x, y bool) bool {
	return (op == BEq) == (x == y)
}

// compareValues applies the typed comparison encoded by an opcode to boxed
// register values, mirroring compareWords for the reference frame.
func compareValues(op ExecOpcode, x, y Value) bool {
	switch op {
	case IEq, INe, ILt, ILe, IGt, IGe:
		return compare(op, x.I, y.I)
	case FEq, FNe, FLt, FLe, FGt, FGe:
		return compare(op, x.Float(), y.Float())
	default:
		panic("invalid value comparison")
	}
}
