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
	if e.Params == 1 {
		r[0] = args[0]
	} else {
		copy(r[:], args[:e.Params])
	}
	for _, lit := range e.Literals {
		r[lit.Index] = lit.Value
	}
	return EvalLeaf(e.Ops, e.Result, r[:])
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
		case FAdd:
			r[d] = FloatWord(r[a].Float() + r[b].Float())
		case FSub:
			r[d] = FloatWord(r[a].Float() - r[b].Float())
		case FMul:
			r[d] = FloatWord(r[a].Float() * r[b].Float())
		case FDiv:
			r[d] = FloatWord(r[a].Float() / r[b].Float())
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
		case IEq:
			r[d] = BoolWord(r[a].Int() == r[b].Int())
		case INe:
			r[d] = BoolWord(r[a].Int() != r[b].Int())
		case ILt:
			r[d] = BoolWord(r[a].Int() < r[b].Int())
		case ILe:
			r[d] = BoolWord(r[a].Int() <= r[b].Int())
		case IGt:
			r[d] = BoolWord(r[a].Int() > r[b].Int())
		case IGe:
			r[d] = BoolWord(r[a].Int() >= r[b].Int())
		case FEq:
			r[d] = BoolWord(r[a].Float() == r[b].Float())
		case FNe:
			r[d] = BoolWord(r[a].Float() != r[b].Float())
		case FLt:
			r[d] = BoolWord(r[a].Float() < r[b].Float())
		case FLe:
			r[d] = BoolWord(r[a].Float() <= r[b].Float())
		case FGt:
			r[d] = BoolWord(r[a].Float() > r[b].Float())
		case FGe:
			r[d] = BoolWord(r[a].Float() >= r[b].Float())
		case BEq:
			r[d] = BoolWord(r[a].Bool() == r[b].Bool())
		case BNe:
			r[d] = BoolWord(r[a].Bool() != r[b].Bool())
		default:
			panic("invalid leaf operation")
		}
	}
	return r[result]
}
