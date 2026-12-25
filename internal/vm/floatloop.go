package vm

type floatStep struct {
	Instruction
	cmp    [2]Instruction
	cost   int
	guards int
}

// FloatCandidate keeps ordinary back edges and single steps in the dispatcher.
func FloatCandidate(code []Instruction, start, end, left, rejected int) bool {
	return start < end && code[start].Op-FAdd <= FDiv-FAdd && left >= 64 && end != rejected
}

// FloatLoop follows a single path through a counted loop. Branches away
// from it return to the dispatcher with the original program counter.
func FloatLoop[T Word | Value](code []Instruction, regs []T, start, end, left int, rejected *int) (int, int) {
	*rejected = end
	var r [64]float64
	next := code[end]
	if end-start > 32 || len(regs) > 64 || next.Op == Next && next.A == next.B {
		return start, left
	}
	var count, n int
	words, word := any(regs).([]Word)
	slots, _ := any(regs).([]Value)
	var ops [16]floatStep
	size, cost := 0, 0
	var dirty uint64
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
			if last.guards == 2 {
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
	if word {
		count, n = words[next.A].Int(), Immediate(next.B)
		if next.Op == Next {
			n = words[next.B].Int()
		}
		for j, v := range words {
			r[j] = v.Float()
		}
	} else {
		count, n = slots[next.A].I, Immediate(next.B)
		if next.Op == Next {
			n = slots[next.B].I
		}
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
			if in.guards > 0 {
				g := in.cmp[0]
				if r[g.A] < r[g.B] {
					if remaining == left {
						return start, left
					}
					remaining -= in.cost + 1
					pc = int(g.D)
					goto done
				}
				g = in.cmp[1]
				if in.guards == 2 && r[g.A] < r[g.B] {
					if remaining == left {
						return start, left
					}
					remaining -= in.cost + 2
					pc = int(g.D)
					goto done
				}
			}
		}
		remaining -= cost
		count++
		if count >= n {
			pc = end + 1
			break
		}
	}
done:
	if left-remaining >= 64 {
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
