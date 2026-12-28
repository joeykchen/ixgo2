package vm

// Publish the post-instruction state before an operation can panic.
// A caller that only needs the result may omit faultPC.
func saveFault(pc, left int, faultPC, budget *int) {
	if faultPC != nil {
		*faultPC, *budget = pc, left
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

// ValueLoop binds a register-only body to a stable window for one batch.
type ValueLoop struct {
	code     []Instruction
	r        []Value
	start, n int
	ops      [2]binaryOp
}

type binaryOp struct {
	op        ExecOpcode
	dst, x, y *Value
}

// BindValues resolves short expressions once. Branches and other instructions
// keep ordinary dispatch, including its accounting for skipped instructions.
func BindValues(code []Instruction, r []Value, start int) ValueLoop {
	l := ValueLoop{code: code, r: r, start: start}
	body := code[start:]
	if len(body) > len(l.ops) {
		return l
	}
	for i, in := range body {
		switch in.Op {
		case IAdd, ISub, IMul, Xor, FAdd, FSub, FMul, FDiv:
			l.ops[i] = binaryOp{in.Op, &r[in.D], &r[in.A], &r[in.B]}
		default:
			return l
		}
	}
	l.n = len(body)
	return l
}

// Run requires budget for a complete pass through the body.
func (l *ValueLoop) Run(left *int) {
	if l.n == 0 {
		RunValues(l.code, l.r, l.start, left)
		return
	}
	*left -= l.n
	l.ops[0].apply()
	if l.n == 2 {
		l.ops[1].apply()
	}
}

func (o *binaryOp) apply() {
	if o.op >= FAdd {
		o.dst.PutFloat(o.op.floatResult(o.x.Float(), o.y.Float()))
	} else {
		o.RunInt()
	}
}

// IntOps exposes the integer-only case to tight loops that charge the
// complete body up front. A fallback or a floating operation returns nil.
func (l *ValueLoop) IntOps() []binaryOp {
	if l.n == 0 || l.ops[0].op >= FAdd || l.ops[1].op >= FAdd {
		return nil
	}
	return l.ops[:l.n]
}

func (o *binaryOp) RunInt() {
	x, y := o.x.I, o.y.I
	var result int
	switch o.op {
	case IAdd:
		result = x + y
	case ISub:
		result = x - y
	case IMul:
		result = x * y
	case Xor:
		result = x ^ y
	default:
		panic("invalid integer operation")
	}
	o.dst.PutInt(result)
}
