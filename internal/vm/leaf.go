package vm

// WordLeaf projects a non-faulting scalar expression into its caller.
// One operation on parameters can dispatch directly. A and B are relative
// to the argument window except for immediate B. Cost includes the callee's
// copies and return. Zero cost marks an unbound target.
type WordLeaf struct {
	Op         ExecOpcode
	A, B, Cost uint16
	Body       *WordExpression
}

func (l *WordLeaf) fits(left int) bool {
	return l.Cost != 0 && int(l.Cost) <= left
}

const LeafSlots = 16

type WordExpression struct {
	Ops            []Instruction
	Literals       []WordLiteral
	Params, Result uint16
}

type WordLiteral struct {
	Index uint16
	Value Word
}

// All inputs are parameters, literals or results of earlier operations.
// Use a private window so the destination may overlap any argument.
func (e *WordExpression) eval(args []Word) Word {
	var r [LeafSlots]Word
	CopyRegisters(r[:], args[:e.Params])
	for _, lit := range e.Literals {
		r[lit.Index] = lit.Value
	}
	return EvalLeaf(e.Ops, e.Result, r[:])
}

// LeafOperand identifies the input kind of a non-faulting binary
// operation supported by EvalLeaf. Comparisons produce a boolean even
// when their inputs are numeric. Zero excludes the opcode from a leaf.
func (op ExecOpcode) LeafOperand() Kind {
	switch op {
	case IAddImm, IAdd, ISub, IMul, And, Or, Xor, AndNot,
		IMin, IMax, UMin, UMax, IEq, INe, ILt, ILe, IGt, IGe:
		return IntKind
	case FAdd, FSub, FMul, FDiv, FMin, FMax,
		FEq, FNe, FLt, FLe, FGt, FGe:
		return FloatKind
	case BEq, BNe:
		return BoolKind
	}
	return 0
}

// Leaf plans contain only scalar arithmetic, so execute them directly.
// The caller charges BodyEnd once and has already checked the budget.
func EvalLeaf(ops []Instruction, result uint16, r []Word) Word {
	for _, in := range ops {
		d, a, b := in.D, in.A, in.B
		switch in.Op {
		case IAddImm:
			r[d] = IntWord(r[a].Int() + Immediate(b))
		case IAdd:
			r[d] = IntWord(r[a].Int() + r[b].Int())
		case ISub:
			r[d] = IntWord(r[a].Int() - r[b].Int())
		case IMul:
			r[d] = IntWord(r[a].Int() * r[b].Int())
		case And:
			r[d] = IntWord(r[a].Int() & r[b].Int())
		case Or:
			r[d] = IntWord(r[a].Int() | r[b].Int())
		case Xor:
			r[d] = IntWord(r[a].Int() ^ r[b].Int())
		case AndNot:
			r[d] = IntWord(r[a].Int() &^ r[b].Int())
		case FAdd, FSub, FMul, FDiv:
			r[d] = FloatWord(in.Op.floatResult(r[a].Float(), r[b].Float()))
		case IMin:
			r[d] = IntWord(min(r[a].Int(), r[b].Int()))
		case IMax:
			r[d] = IntWord(max(r[a].Int(), r[b].Int()))
		case UMin:
			r[d] = IntWord(int(min(uint(r[a].Int()), uint(r[b].Int()))))
		case UMax:
			r[d] = IntWord(int(max(uint(r[a].Int()), uint(r[b].Int()))))
		case FMin:
			r[d] = FloatWord(min(r[a].Float(), r[b].Float()))
		case FMax:
			r[d] = FloatWord(max(r[a].Float(), r[b].Float()))
		case IEq, INe, ILt, ILe, IGt, IGe, FEq, FNe, FLt, FLe, FGt, FGe:
			r[d] = BoolWord(compareWords(in.Op, r[a], r[b]))
		case BEq, BNe:
			r[d] = BoolWord(compareBools(in.Op, r[a].Bool(), r[b].Bool()))
		default:
			panic("invalid leaf operation")
		}
	}
	return r[result]
}
