package vm

type Adapter func(r []Value, d, x, y uint16)
type NativeCall struct {
	X, Y   uint16
	Invoke Adapter
	Scalar WordCall
}

// A planned pair still costs two instructions. At a budget cut execute
// the first copy normally so a resumed call can start at the second.
func copySource(a, hint uint16, pc, left int) (uint16, int, int) {
	if hint != 0 && left > 0 {
		return hint - 1, pc + 1, left - 1
	}
	return a, pc, left
}

// Typed copies change only the selected lane. Move transfers the whole slot.
func (in *Instruction) copyValue(r []Value, src uint16) {
	switch in.Op {
	case Move:
		r[in.D] = r[src]
	case CopyInt:
		r[in.D].I = r[src].I
	case CopyFloat:
		r[in.D].F = r[src].F
	case CopyBool:
		r[in.D].B = r[src].B
	}
}

func (in Instruction) offset(a, b int) int {
	if in.Op == IAdd {
		return a + b
	}
	return a - b
}

// StepMixed handles the short runs between calls and field accesses.
// Keep the same copy hints and value representation as the full loop.
func (in Instruction) StepMixed(r []Value, pc, left int) (int, int, bool) {
	switch in.Op {
	case Move, CopyInt, CopyFloat, CopyBool:
		src, next, rest := copySource(in.A, in.B, pc, left)
		in.copyValue(r, src)
		return next, rest, true
	case IAdd, ISub:
		r[in.D].putInt(in.offset(r[in.A].I, r[in.B].I))
	case True, False:
		pc = in.branch(r[in.A].B, pc)
	default:
		return 0, 0, false
	}
	return pc, left, true
}

func (in Instruction) branch(value bool, next int) int {
	if value == (in.Op == True) {
		return int(in.D)
	}
	return next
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

//go:noinline
func RunWords(code []Instruction, words []Word, pc int, budget, faultPC *int, globals []Value, calls []NativeCall, stop *Interrupt) int {
	left := *budget
	for pc < len(code) && left != 0 {
		in := code[pc]
		pc++
		left--
		d, a, b := in.D, in.A, in.B
		switch in.Op {
		case Move, CopyInt, CopyFloat, CopyBool:
			a, pc, left = copySource(a, b, pc, left)
			words[d] = words[a]
		case Jump:
			pc = int(d)
		case True, False:
			pc = in.branch(words[a].Bool(), pc)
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
		case NextImm:
			next := words[a].Int() + 1
			words[a] = IntWord(next)
			if next < Immediate(b) {
				pc = int(d)
			}
		case Next:
			next := words[a].Int() + 1
			words[a] = IntWord(next)
			if next < words[b].Int() {
				pc = int(d)
			}
		case I2F:
			words[d] = FloatWord(float64(words[a].Int()))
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
		case FAdd:
			words[d] = FloatWord(words[a].Float() + words[b].Float())
		case FSub:
			words[d] = FloatWord(words[a].Float() - words[b].Float())
		case FMul:
			words[d] = FloatWord(words[a].Float() * words[b].Float())
		case FDiv:
			words[d] = FloatWord(words[a].Float() / words[b].Float())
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
		default:
			*budget = left + 1 // Only the scheduler charges its own instructions.
			return pc - 1
		}
	}
	*budget = left
	return pc
}

//go:noinline
func RunValues(code []Instruction, r []Value, pc int, budget, faultPC *int, globals []Value, calls []NativeCall, stop *Interrupt) int {
	left := *budget
	for pc < len(code) && left != 0 {
		in := code[pc]
		pc++
		left--
		d, a, b := in.D, in.A, in.B
		switch in.Op {
		case Move:
			a, pc, left = copySource(a, b, pc, left)
			r[d] = r[a]
		case CopyInt:
			a, pc, left = copySource(a, b, pc, left)
			r[d].I = r[a].I
		case CopyFloat:
			a, pc, left = copySource(a, b, pc, left)
			r[d].F = r[a].F
		case CopyBool:
			a, pc, left = copySource(a, b, pc, left)
			r[d].B = r[a].B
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
		case NextImm:
			r[a].I++
			if r[a].I < Immediate(b) {
				pc = int(d)
			}
		case Next:
			r[a].I++
			if r[a].I < r[b].I {
				pc = int(d)
			}
		case I2F:
			r[d].putFloat(float64(r[a].I))
		case F2I:
			r[d].putInt(int(r[a].F))
		case Not:
			r[d].putBool(!r[a].B)
		case INeg:
			r[d].putInt(-r[a].I)
		case FNeg:
			r[d].putFloat(-r[a].F)
		case Inv:
			r[d].putInt(^r[a].I)
		case IMin:
			r[d].putInt(min(r[a].I, r[b].I))
		case IMax:
			r[d].putInt(max(r[a].I, r[b].I))
		case UMin:
			r[d].putInt(int(min(uint(r[a].I), uint(r[b].I))))
		case UMax:
			r[d].putInt(int(max(uint(r[a].I), uint(r[b].I))))
		case FMin:
			r[d].putFloat(min(r[a].F, r[b].F))
		case FMax:
			r[d].putFloat(max(r[a].F, r[b].F))
		case IAddImm:
			r[d].putInt(r[a].I + Immediate(b))
		case IAdd:
			r[d].putInt(r[a].I + r[b].I)
		case ISub:
			r[d].putInt(r[a].I - r[b].I)
		case IMul:
			r[d].putInt(r[a].I * r[b].I)
		case IDiv:
			if faultPC != nil {
				*faultPC, *budget = pc, left
			}
			r[d].putInt(r[a].I / r[b].I)
		case IRem:
			if faultPC != nil {
				*faultPC, *budget = pc, left
			}
			r[d].putInt(r[a].I % r[b].I)
		case And:
			r[d].putInt(r[a].I & r[b].I)
		case Or:
			r[d].putInt(r[a].I | r[b].I)
		case Xor:
			r[d].putInt(r[a].I ^ r[b].I)
		case AndNot:
			r[d].putInt(r[a].I &^ r[b].I)
		case Shl:
			if faultPC != nil {
				*faultPC, *budget = pc, left
			}
			r[d].putInt(r[a].I << r[b].I)
		case Shr:
			if faultPC != nil {
				*faultPC, *budget = pc, left
			}
			r[d].putInt(r[a].I >> r[b].I)
		case FAdd:
			r[d].putFloat(r[a].F + r[b].F)
		case FSub:
			r[d].putFloat(r[a].F - r[b].F)
		case FMul:
			r[d].putFloat(r[a].F * r[b].F)
		case FDiv:
			r[d].putFloat(r[a].F / r[b].F)
		case IEq:
			r[d].putBool(r[a].I == r[b].I)
		case INe:
			r[d].putBool(r[a].I != r[b].I)
		case ILt:
			r[d].putBool(r[a].I < r[b].I)
		case ILe:
			r[d].putBool(r[a].I <= r[b].I)
		case IGt:
			r[d].putBool(r[a].I > r[b].I)
		case IGe:
			r[d].putBool(r[a].I >= r[b].I)
		case FEq:
			r[d].putBool(r[a].F == r[b].F)
		case FNe:
			r[d].putBool(r[a].F != r[b].F)
		case FLt:
			r[d].putBool(r[a].F < r[b].F)
		case FLe:
			r[d].putBool(r[a].F <= r[b].F)
		case FGt:
			r[d].putBool(r[a].F > r[b].F)
		case FGe:
			r[d].putBool(r[a].F >= r[b].F)
		case BEq:
			r[d].putBool(r[a].B == r[b].B)
		case BNe:
			r[d].putBool(r[a].B != r[b].B)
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
			r[d].putInt(globals[a].I)
		case LoadFloat:
			r[d].putFloat(globals[a].F)
		case LoadBool:
			r[d].putBool(globals[a].B)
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
			r[d].putBool(r[a].Text == r[b].Text)
		case SNe:
			r[d].putBool(r[a].Text != r[b].Text)
		case SLt:
			r[d].putBool(r[a].Text < r[b].Text)
		case SLe:
			r[d].putBool(r[a].Text <= r[b].Text)
		case SGt:
			r[d].putBool(r[a].Text > r[b].Text)
		case SGe:
			r[d].putBool(r[a].Text >= r[b].Text)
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
