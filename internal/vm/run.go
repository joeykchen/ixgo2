package vm

var copyKinds = [...]Kind{CopyInt: IntKind, CopyFloat: FloatKind, CopyBool: BoolKind}

// CopyRegisters moves arguments or results between possibly overlapping windows.
func CopyRegisters[T Value | Word](dst, src []T) {
	switch len(src) {
	case 1:
		dst[0] = src[0]
	case 2:
		dst[0], dst[1] = src[0], src[1]
	default:
		copy(dst, src)
	}
}

// CopySource consumes a fused copy only if the discarded write cannot
// change a register. Copying a scalar back to an untyped or reused source
// must still set its kind and clear old references.
func (in Instruction) CopySource(r []Value, pc, left int) (uint16, int, int) {
	if in.B != 0 && left > 0 {
		// PlanCopies retains A as the net source for every copy back.
		// Word registers carry no type tag or references.
		if r != nil && in.Op != Move && in.B-1 == in.A {
			src := &r[in.A]
			if src.Kind != copyKinds[in.Op] || src.X != nil || src.Text != "" {
				return in.A, pc, left
			}
		}
		return in.B - 1, pc + 1, left - 1
	}
	return in.A, pc, left
}

// CopyTo fully replaces the destination, dropping any inactive references.
func (in Instruction) CopyTo(dst, src *Value) {
	switch in.Op {
	case Move:
		*dst = *src
	case CopyInt:
		*dst = Integer(src.I)
	case CopyFloat:
		*dst = Number(src.F)
	case CopyBool:
		*dst = Boolean(src.B)
	}
}

// Run executes one register window until a scheduler instruction or budget
// boundary. Both layouts use the same instruction and fault accounting.
// Return the PC of the first unprocessed instruction.
func Run[T Word | Value](code []Instruction, regs []T, pc int, budget, faultPC *int, globals []Value, calls []NativeCall, stop *Interrupt) int {
	if words, ok := any(regs).([]Word); ok {
		return RunWords(code, words, pc, budget, faultPC, globals, calls, stop)
	}
	return RunValues(code, any(regs).([]Value), pc, budget, faultPC, globals, calls, stop)
}

func RunWords(code []Instruction, words []Word, pc int, budget, faultPC *int, globals []Value, calls []NativeCall, stop *Interrupt) int {
	return RunWordFrame(code, words, pc, budget, faultPC, globals, calls, stop, nil)
}

func (in Instruction) advance(words []Word) (int, int) {
	next := words[in.A].Int() + 1
	words[in.A] = IntWord(next)
	if in.Op == NextImm {
		return next, Immediate(in.B)
	}
	return next, words[in.B].Int()
}

// RunWordFrame accepts an optional table of leaves indexed by call target.
// Leave the original call to the scheduler whenever it could suspend.
//
//go:noinline
func RunWordFrame(code []Instruction, words []Word, pc int, budget, faultPC *int, globals []Value, calls []NativeCall, stop *Interrupt, leaves []WordLeaf) int {
	var rejected int
	left := *budget
	for pc < len(code) && left != 0 {
		in := code[pc]
		pc++
		left--
		d, a, b := in.D, in.A, in.B
	apply:
		switch in.Op {
		case Move, CopyInt, CopyFloat, CopyBool:
			// Word frames cannot retain references, so a fused copy only
			// advances to the paired source. Keep this branch inline in the
			// hot scalar loop.
			if in.B != 0 && left > 0 {
				a, pc, left = in.B-1, pc+1, left-1
			}
			words[d] = words[a]
		case Jump:
			pc = int(d)
		case True, False:
			if words[a].Bool() == (in.Op == True) {
				pc = int(d)
			}
		case JumpIEqImm:
			if words[a].Int() == Immediate(b) {
				pc = int(d)
			}
		case JumpIEq:
			if words[a].Int() == words[b].Int() {
				pc = int(d)
			}
		case JumpINeImm:
			if words[a].Int() != Immediate(b) {
				pc = int(d)
			}
		case JumpINe:
			if words[a].Int() != words[b].Int() {
				pc = int(d)
			}
		case JumpILtImm:
			if words[a].Int() < Immediate(b) {
				pc = int(d)
			}
		case JumpILt:
			if words[a].Int() < words[b].Int() {
				pc = int(d)
			}
		case JumpIGeImm:
			if words[a].Int() >= Immediate(b) {
				pc = int(d)
			}
		case JumpIGe:
			if words[a].Int() >= words[b].Int() {
				pc = int(d)
			}
		case JumpFEq:
			if words[a].Float() == words[b].Float() {
				pc = int(d)
			}
		case JumpFNe:
			if words[a].Float() != words[b].Float() {
				pc = int(d)
			}
		case JumpFLt:
			if words[a].Float() < words[b].Float() {
				pc = int(d)
			}
		case JumpFNotLt:
			if !(words[a].Float() < words[b].Float()) {
				pc = int(d)
			}
		case JumpFLe:
			if words[a].Float() <= words[b].Float() {
				pc = int(d)
			}
		case JumpFNotLe:
			if !(words[a].Float() <= words[b].Float()) {
				pc = int(d)
			}
		case NextImm, Next:
			if next, limit := in.advance(words); next < limit {
				end := pc - 1
				pc = int(d)
				if FloatCandidate(code, pc, end, left, rejected) {
					pc, left = FloatLoop(code, words, pc, end, left, next, limit, &rejected)
				}
			}
		case F2I:
			words[d] = IntWord(int(words[a].Float()))
		case Not:
			words[d] = BoolWord(!words[a].Bool())
		case INeg:
			words[d] = IntWord(-words[a].Int())
		case FNeg:
			words[d] = FloatWord(-words[a].Float())
		case Inv:
			words[d] = IntWord(^words[a].Int())
		case IMin:
			words[d] = IntWord(min(words[a].Int(), words[b].Int()))
		case IMax:
			words[d] = IntWord(max(words[a].Int(), words[b].Int()))
		case UMin:
			words[d] = IntWord(int(min(uint(words[a].Int()), uint(words[b].Int()))))
		case UMax:
			words[d] = IntWord(int(max(uint(words[a].Int()), uint(words[b].Int()))))
		case FMin:
			words[d] = FloatWord(min(words[a].Float(), words[b].Float()))
		case FMax:
			words[d] = FloatWord(max(words[a].Float(), words[b].Float()))
		case IAddImm:
			words[d] = IntWord(words[a].Int() + Immediate(b))
		case IAdd:
			words[d] = IntWord(words[a].Int() + words[b].Int())
		case ISub:
			words[d] = IntWord(words[a].Int() - words[b].Int())
		case IMul:
			words[d] = IntWord(words[a].Int() * words[b].Int())
		case IDiv:
			if faultPC != nil {
				*faultPC, *budget = pc, left
			}
			words[d] = IntWord(words[a].Int() / words[b].Int())
		case IRem:
			if faultPC != nil {
				*faultPC, *budget = pc, left
			}
			words[d] = IntWord(words[a].Int() % words[b].Int())
		case And:
			words[d] = IntWord(words[a].Int() & words[b].Int())
		case Or:
			words[d] = IntWord(words[a].Int() | words[b].Int())
		case Xor:
			words[d] = IntWord(words[a].Int() ^ words[b].Int())
		case AndNot:
			words[d] = IntWord(words[a].Int() &^ words[b].Int())
		case Shl:
			if faultPC != nil {
				*faultPC, *budget = pc, left
			}
			words[d] = IntWord(words[a].Int() << words[b].Int())
		case Shr:
			if faultPC != nil {
				*faultPC, *budget = pc, left
			}
			words[d] = IntWord(words[a].Int() >> words[b].Int())
		case IEq:
			words[d] = BoolWord(words[a].Int() == words[b].Int())
		case INe:
			words[d] = BoolWord(words[a].Int() != words[b].Int())
		case ILt:
			words[d] = BoolWord(words[a].Int() < words[b].Int())
		case ILe:
			words[d] = BoolWord(words[a].Int() <= words[b].Int())
		case IGt:
			words[d] = BoolWord(words[a].Int() > words[b].Int())
		case IGe:
			words[d] = BoolWord(words[a].Int() >= words[b].Int())
		case FEq:
			words[d] = BoolWord(words[a].Float() == words[b].Float())
		case FNe:
			words[d] = BoolWord(words[a].Float() != words[b].Float())
		case FLt:
			words[d] = BoolWord(words[a].Float() < words[b].Float())
		case FLe:
			words[d] = BoolWord(words[a].Float() <= words[b].Float())
		case FGt:
			words[d] = BoolWord(words[a].Float() > words[b].Float())
		case FGe:
			words[d] = BoolWord(words[a].Float() >= words[b].Float())
		case BEq:
			words[d] = BoolWord(words[a].Bool() == words[b].Bool())
		case BNe:
			words[d] = BoolWord(words[a].Bool() != words[b].Bool())
		case Zero:
			words[d] = 0
		case I2F:
			// Publish each result before reading the next operands. The
			// destination can alias either input to the arithmetic.
			words[d] = FloatWord(float64(words[a].Int()))
			if left == 0 || pc == len(code) {
				continue
			}
			in = code[pc]
			if in.Op < FAdd || in.Op > FDiv {
				continue
			}
			pc++
			left--
			d, a, b = in.D, in.A, in.B
			fallthrough
		case FAdd, FSub, FMul, FDiv:
			x, y := words[a].Float(), words[b].Float()
			switch in.Op {
			case FMul:
				x *= y
			case FAdd:
				x += y
			case FSub:
				x -= y
			case FDiv:
				x /= y
			}
			words[d] = FloatWord(x)
			// Enter the ordinary call path with its own PC and budget.
			if left == 0 || pc == len(code) || code[pc].Op != Host {
				continue
			}
			d, a = code[pc].D, code[pc].A
			pc++
			left--
			fallthrough
		case Host:
			*faultPC, *budget = pc, left
			site := &calls[a]
			x, y := site.X, site.Y
			switch f := site.Scalar.target.(type) {
			case nil:
				// A guarded panic may need a tagged host call. Leave both
				// the instruction and its budget to the scheduler.
				*budget = left + 1
				return pc - 1
			case func(float64, float64) float64:
				words[d] = FloatWord(f(words[x].Float(), words[y].Float()))
			case func(int, int) int:
				words[d] = IntWord(f(words[x].Int(), words[y].Int()))
			default:
				f.(WordAdapter)(words, d, x, y)
			}
			if stop != nil && stop.Stopped() {
				*budget = 0
				return pc
			}
			// Consume the accumulation and loop test only after the host
			// has completed and the interruption check has passed.
			if left >= 2 && pc+1 < len(code) {
				op, next := code[pc], code[pc+1]
				if (next.Op == Next || next.Op == NextImm) && (op.Op == IAdd || op.Op == FAdd) {
					if op.Op == IAdd {
						words[op.D] = IntWord(words[op.A].Int() + words[op.B].Int())
					} else {
						words[op.D] = FloatWord(words[op.A].Float() + words[op.B].Float())
					}
					pc += 2
					left -= 2
					if i, limit := next.advance(words); i < limit {
						pc = int(next.D)
					}
				}
			}
		case LoadInt:
			words[d] = IntWord(globals[a].I)
		case LoadFloat:
			words[d] = FloatWord(globals[a].F)
		case LoadBool:
			words[d] = BoolWord(globals[a].B)
		case StoreInt:
			globals[d].I = words[a].Int()
		case StoreFloat:
			globals[d].F = words[a].Float()
		case StoreBool:
			globals[d].B = words[a].Bool()
		case Call:
			if int(a) < len(leaves) {
				leaf := &leaves[a]
				if cost := int(leaf.Cost); cost != 0 && cost <= left {
					left -= cost
					if leaf.Op == Invalid {
						words[d] = leaf.Body.eval(words[b:])
						continue
					}
					in.Op = leaf.Op
					a = b + leaf.A
					if in.Op == IAddImm {
						b = leaf.B
					} else {
						b += leaf.B
					}
					goto apply
				}
			}
			fallthrough
		default:
			*budget = left + 1 // Only the scheduler charges its own instructions.
			return pc - 1
		}
	}
	*budget = left
	return pc
}

// RunValues also serves as the unplanned reference for counted loops.
func RunValues(code []Instruction, r []Value, pc int, budget, faultPC *int, globals []Value, calls []NativeCall, stop *Interrupt) int {
	return RunValueFrame(code, r, pc, budget, faultPC, globals, calls, stop, nil)
}

// NextValues charges iterations against the caller's remaining budget.
// A non-nil rejection cache enables tracing for this execution frame.
func (in Instruction) NextValues(code []Instruction, r []Value, pc, left int, rejected *int) (int, int) {
	r[in.A].I++
	limit := Immediate(in.B)
	if in.Op == Next {
		limit = r[in.B].I
	}
	if r[in.A].I >= limit {
		return pc, left
	}
	start, end := int(in.D), pc-1
	if rejected != nil && FloatCandidate(code, start, end, left, *rejected) {
		return FloatLoop(code, r, start, end, left, r[in.A].I, limit, rejected)
	}
	return start, left
}

// RunValueFrame shares the scheduler's loop planning state until an extension
// instruction, fault, interrupt or budget boundary returns control.
//
//go:noinline
func RunValueFrame(code []Instruction, r []Value, pc int, budget, faultPC *int, globals []Value, calls []NativeCall, stop *Interrupt, rejected *int) int {
	left := *budget
	for pc < len(code) && left != 0 {
		in := code[pc]
		pc++
		left--
		d, a, b := in.D, in.A, in.B
		switch in.Op {
		case Move, CopyInt, CopyFloat, CopyBool:
			if b != 0 {
				a, pc, left = in.CopySource(r, pc, left)
			}
			in.CopyTo(&r[d], &r[a])
		case Jump:
			pc = int(d)
		case True:
			if r[a].B {
				pc = int(d)
			}
		case False:
			if !r[a].B {
				pc = int(d)
			}
		case JumpIEqImm:
			if r[a].I == Immediate(b) {
				pc = int(d)
			}
		case JumpIEq:
			if r[a].I == r[b].I {
				pc = int(d)
			}
		case JumpINeImm:
			if r[a].I != Immediate(b) {
				pc = int(d)
			}
		case JumpINe:
			if r[a].I != r[b].I {
				pc = int(d)
			}
		case JumpILtImm:
			if r[a].I < Immediate(b) {
				pc = int(d)
			}
		case JumpILt:
			if r[a].I < r[b].I {
				pc = int(d)
			}
		case JumpIGeImm:
			if r[a].I >= Immediate(b) {
				pc = int(d)
			}
		case JumpIGe:
			if r[a].I >= r[b].I {
				pc = int(d)
			}
		case JumpFEq:
			if r[a].F == r[b].F {
				pc = int(d)
			}
		case JumpFNe:
			if r[a].F != r[b].F {
				pc = int(d)
			}
		case JumpFLt:
			if r[a].F < r[b].F {
				pc = int(d)
			}
		case JumpFNotLt:
			if !(r[a].F < r[b].F) {
				pc = int(d)
			}
		case JumpFLe:
			if r[a].F <= r[b].F {
				pc = int(d)
			}
		case JumpFNotLe:
			if !(r[a].F <= r[b].F) {
				pc = int(d)
			}
		case NextImm, Next:
			pc, left = in.NextValues(code, r, pc, left, rejected)
		case I2F:
			r[d].PutFloat(float64(r[a].I))
		case F2I:
			r[d].PutInt(int(r[a].F))
		case Not:
			r[d].PutBool(!r[a].B)
		case INeg:
			r[d].PutInt(-r[a].I)
		case FNeg:
			r[d].PutFloat(-r[a].F)
		case Inv:
			r[d].PutInt(^r[a].I)
		case IMin:
			r[d].PutInt(min(r[a].I, r[b].I))
		case IMax:
			r[d].PutInt(max(r[a].I, r[b].I))
		case UMin:
			r[d].PutInt(int(min(uint(r[a].I), uint(r[b].I))))
		case UMax:
			r[d].PutInt(int(max(uint(r[a].I), uint(r[b].I))))
		case FMin:
			r[d].PutFloat(min(r[a].F, r[b].F))
		case FMax:
			r[d].PutFloat(max(r[a].F, r[b].F))
		case IAddImm:
			r[d].PutInt(r[a].I + Immediate(b))
		case IAdd:
			r[d].PutInt(r[a].I + r[b].I)
		case ISub:
			r[d].PutInt(r[a].I - r[b].I)
		case IMul:
			r[d].PutInt(r[a].I * r[b].I)
		case IDiv:
			if faultPC != nil {
				*faultPC, *budget = pc, left
			}
			r[d].PutInt(r[a].I / r[b].I)
		case IRem:
			if faultPC != nil {
				*faultPC, *budget = pc, left
			}
			r[d].PutInt(r[a].I % r[b].I)
		case And:
			r[d].PutInt(r[a].I & r[b].I)
		case Or:
			r[d].PutInt(r[a].I | r[b].I)
		case Xor:
			r[d].PutInt(r[a].I ^ r[b].I)
		case AndNot:
			r[d].PutInt(r[a].I &^ r[b].I)
		case Shl:
			if faultPC != nil {
				*faultPC, *budget = pc, left
			}
			r[d].PutInt(r[a].I << r[b].I)
		case Shr:
			if faultPC != nil {
				*faultPC, *budget = pc, left
			}
			r[d].PutInt(r[a].I >> r[b].I)
		case FAdd:
			r[d].PutFloat(r[a].F + r[b].F)
		case FSub:
			r[d].PutFloat(r[a].F - r[b].F)
		case FMul:
			r[d].PutFloat(r[a].F * r[b].F)
		case FDiv:
			r[d].PutFloat(r[a].F / r[b].F)
		case IEq:
			r[d].PutBool(r[a].I == r[b].I)
		case INe:
			r[d].PutBool(r[a].I != r[b].I)
		case ILt:
			r[d].PutBool(r[a].I < r[b].I)
		case ILe:
			r[d].PutBool(r[a].I <= r[b].I)
		case IGt:
			r[d].PutBool(r[a].I > r[b].I)
		case IGe:
			r[d].PutBool(r[a].I >= r[b].I)
		case FEq:
			r[d].PutBool(r[a].F == r[b].F)
		case FNe:
			r[d].PutBool(r[a].F != r[b].F)
		case FLt:
			r[d].PutBool(r[a].F < r[b].F)
		case FLe:
			r[d].PutBool(r[a].F <= r[b].F)
		case FGt:
			r[d].PutBool(r[a].F > r[b].F)
		case FGe:
			r[d].PutBool(r[a].F >= r[b].F)
		case BEq:
			r[d].PutBool(r[a].B == r[b].B)
		case BNe:
			r[d].PutBool(r[a].B != r[b].B)
		case Zero:
			r[d] = Value{}
		case Host:
			*faultPC, *budget = pc, left
			site := &calls[a]
			site.Invoke(r, d, site.X, site.Y)
			if stop != nil && stop.Stopped() {
				*budget = 0
				return pc
			}
		case LoadInt:
			r[d].PutInt(globals[a].I)
		case LoadFloat:
			r[d].PutFloat(globals[a].F)
		case LoadBool:
			r[d].PutBool(globals[a].B)
		case StoreInt:
			globals[d].I = r[a].I
		case StoreFloat:
			globals[d].F = r[a].F
		case StoreBool:
			globals[d].B = r[a].B
		case SMin:
			r[d] = Str(min(r[a].Text, r[b].Text))
		case SMax:
			r[d] = Str(max(r[a].Text, r[b].Text))
		case Cat:
			r[d] = Str(r[a].Text + r[b].Text)
		case SEq:
			r[d].PutBool(r[a].Text == r[b].Text)
		case SNe:
			r[d].PutBool(r[a].Text != r[b].Text)
		case SLt:
			r[d].PutBool(r[a].Text < r[b].Text)
		case SLe:
			r[d].PutBool(r[a].Text <= r[b].Text)
		case SGt:
			r[d].PutBool(r[a].Text > r[b].Text)
		case SGe:
			r[d].PutBool(r[a].Text >= r[b].Text)
		case Load:
			r[d] = globals[a]
		case Store:
			globals[d] = r[a]
		default:
			if in.Op >= Extension {
				*budget = left + 1 // Only the scheduler charges its own instructions.
				return pc - 1
			}
			panic("invalid opcode")
		}
	}
	*budget = left
	return pc
}
