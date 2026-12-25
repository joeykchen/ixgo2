package vm

// The scratch window stays on the stack. A bit per register tracks the
// destinations that must be committed on every successful trip.
const floatLoopBudget = 64

type floatStep struct {
	Instruction
	cmp    [2]Instruction
	cost   int
	guards int
}

// FloatCandidate keeps ordinary back edges and single steps in the dispatcher.
func FloatCandidate(code []Instruction, start, end, left, rejected int) bool {
	return start < end && code[start].Op-FAdd <= FDiv-FAdd && left >= floatLoopBudget && end != rejected
}

// FloatLoop follows a single path through a counted loop. Branches away
// from it return to the dispatcher with the original program counter.
func FloatLoop[T Word | Value](code []Instruction, regs []T, start, end, left, count, limit int, rejected *int) (int, int) {
	*rejected = end
	var r [64]float64
	next := code[end]
	if end-start > 32 || len(regs) > len(r) || next.Op == Next && next.A == next.B {
		return start, left
	}
	words, word := any(regs).([]Word)
	slots, _ := any(regs).([]Value)
	var ops [16]floatStep
	size, cost := 0, 0
	var dirty uint64
	// Follow the false edge of < and record the other PC as an exit.
	// A branch can skip arbitrary code, but the trace itself contains
	// only non-trapping operations and moves strictly forward.
	for pc := start; pc < end; {
		in := code[pc]
		pc++
		cost++
		switch in.Op {
		case FAdd, FSub, FMul, FDiv:
			if in.D == next.A || next.Op == Next && in.D == next.B || size == len(ops) {
				return start, left
			}
			dirty |= 1 << in.D
			ops[size] = floatStep{Instruction: in, cost: cost}
			size++
		case JumpFLt, JumpFNotLt:
			if in.Op == JumpFNotLt {
				if int(in.D) <= pc || int(in.D) > end {
					return start, left
				}
				in.D, pc = uint16(pc), int(in.D)
			}
			if size == 0 {
				return start, left
			}
			last := &ops[size-1]
			if last.guards == len(last.cmp) {
				return start, left
			}
			last.cmp[last.guards] = in
			last.guards++
		default:
			return start, left
		}
		if in.A == next.A || in.B == next.A {
			return start, left
		}
	}
	// The counter and limit cannot alias a floating destination. A
	// shadow window lets a failed first guard leave both frames untouched.
	if word {
		for j, v := range words {
			r[j] = v.Float()
		}
	} else {
		for j := range slots {
			r[j] = slots[j].F
		}
	}
	pc := start
	cost++
	if left < cost {
		return start, left
	}
	remaining := left
	for remaining >= cost {
		for j := range ops[:size] {
			in := &ops[j]
			d, a, b := in.D, in.A, in.B
			switch in.Op {
			case FAdd:
				r[d] = r[a] + r[b]
			case FSub:
				r[d] = r[a] - r[b]
			case FMul:
				r[d] = r[a] * r[b]
			case FDiv:
				r[d] = r[a] / r[b]
			}
			if in.guards == 0 {
				continue
			}
			g := in.cmp[0]
			offset := 1
			if !(r[g.A] < r[g.B]) {
				if in.guards == 1 {
					continue
				}
				g = in.cmp[1]
				offset++
				if !(r[g.A] < r[g.B]) {
					continue
				}
			}
			if remaining == left {
				return start, left
			}
			remaining -= in.cost + offset
			pc = int(g.D)
			goto done
		}
		remaining -= cost
		count++
		if count >= limit {
			pc = end + 1
			break
		}
	}
done:
	if left-remaining >= floatLoopBudget {
		*rejected = 0
	}
	if word {
		for j := range words {
			if dirty&(1<<j) != 0 {
				words[j] = FloatWord(r[j])
			}
		}
		words[next.A] = IntWord(count)
	} else {
		for j := range slots {
			if dirty&(1<<j) != 0 {
				slots[j].PutFloat(r[j])
			}
		}
		slots[next.A].I = count
	}
	return pc, remaining
}
