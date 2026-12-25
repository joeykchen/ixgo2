package vm

// Keep planning off the single-step path. Avoid re-planning an unproductive
// back edge on every trip through the same dispatch batch.
const floatLoopBudget = 64

type floatStep struct {
	Instruction
	cmp    [2]Instruction
	cost   int
	guards int
}

type floatTrace struct {
	steps     [16]floatStep
	size      int
	cost      int // includes Next
	writes    uint64
	induction uint16 // one-based destination of the loop counter conversion
}

// FloatCandidate keeps ordinary back edges and single steps in the dispatcher.
func FloatCandidate(code []Instruction, start, end, left, rejected int) bool {
	if start >= end || left < floatLoopBudget || end == rejected {
		return false
	}
	op := code[start].Op
	return op >= FAdd && op <= FDiv || op == I2F
}

// Follow the false edge of < and record the other PC as an exit. A
// branch can skip arbitrary code, but the trace itself contains only
// non-trapping operations and moves strictly forward.
func (t *floatTrace) build(code []Instruction, start, end, prefer int) bool {
	next := code[end]
	for pc := start; pc < end; {
		in := code[pc]
		pc++
		t.cost++
		// The counter lives outside the floating window. Only its
		// conversion can read it, and no other integer is available.
		if in.Op == I2F {
			if pc != start+1 || in.A != next.A {
				return false
			}
		} else if in.A == next.A || in.B == next.A {
			return false
		}
		switch in.Op {
		case FAdd, FSub, FMul, FDiv, I2F, FNeg, CopyFloat:
			if in.Op == CopyFloat && in.B != 0 {
				return false
			}
			if in.D == next.A || next.Op == Next && in.D == next.B || t.size == len(t.steps) {
				return false
			}
			t.writes |= 1 << in.D
			if in.Op == I2F {
				t.induction = in.D + 1
				continue
			}
			t.steps[t.size] = floatStep{Instruction: in, cost: t.cost}
			t.size++
		case JumpFLt, JumpFNotLt:
			if in.Op == JumpFNotLt {
				if int(in.D) <= pc || int(in.D) > end {
					return false
				}
				in.D, pc = uint16(pc), int(in.D)
			}
			in.Op = JumpFLt
			if int(in.D) == prefer && prefer >= pc && prefer <= end {
				in.Op = JumpFNotLt
				in.D, pc = uint16(pc), prefer
			}
			if t.size == 0 {
				return false
			}
			last := &t.steps[t.size-1]
			if last.guards == len(last.cmp) {
				return false
			}
			last.cmp[last.guards] = in
			last.guards++
		default:
			return false
		}
	}

	t.cost++
	return true
}

// FloatLoop follows a single path through a counted loop. Branches away
// from it return to the dispatcher with the original program counter.
func FloatLoop[T Word | Value](code []Instruction, regs []T, start, end, left, count, limit int, rejected *int) (int, int) {
	*rejected = end
	var trace floatTrace
	var r [64]float64
	next := code[end]
	if end-start > 32 || len(regs) > len(r) || next.Op == Next && next.A == next.B {
		return start, left
	}
	prefer := 0
retry:
	if !trace.build(code, start, end, prefer) || left < trace.cost {
		return start, left
	}
	words, word := any(regs).([]Word)
	slots, _ := any(regs).([]Value)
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
	pc, remaining, updated := trace.run(&r, start, end, left, count, limit)
	// Until a full trip completes the write mask can contain untouched
	// registers. Retry on the dispatcher without publishing partial values.
	if updated == count {
		// If a guard exits immediately, follow its other path once. The
		// scratch window hasn't been committed, so replay is unobservable.
		if prefer == 0 && pc > start && pc <= end {
			prefer = pc
			trace = floatTrace{}
			goto retry
		}
		return start, left
	}
	if left-remaining >= floatLoopBudget {
		*rejected = 0
	}
	if word {
		for j := range words {
			if trace.writes&(1<<j) != 0 {
				words[j] = FloatWord(r[j])
			}
		}
		words[next.A] = IntWord(updated)
	} else {
		for j := range slots {
			if trace.writes&(1<<j) != 0 {
				slots[j].PutFloat(r[j])
			}
		}
		slots[next.A].I = updated
	}
	return pc, remaining
}

func (trace *floatTrace) run(r *[64]float64, start, end, left, count, limit int) (int, int, int) {
	remaining := left
	steps := trace.steps[:trace.size]
	// Execute an unguarded arithmetic prefix directly from the trace.
	var mul, add Instruction
	if len(steps) > 0 && steps[0].Op == FMul && steps[0].guards == 0 {
		mul, steps = steps[0].Instruction, steps[1:]
		if len(steps) > 0 && steps[0].Op == FAdd && steps[0].guards == 0 {
			add, steps = steps[0].Instruction, steps[1:]
		}
	}
	for remaining >= trace.cost {
		if trace.induction != 0 {
			r[trace.induction-1] = float64(count)
		}
		if mul.Op == FMul {
			r[mul.D] = float64(r[mul.A] * r[mul.B])
			if add.Op == FAdd {
				r[add.D] = r[add.A] + r[add.B]
			}
		}
		for j := range steps {
			in := &steps[j]
			d, a, b := in.D, in.A, in.B
			switch in.Op {
			case FNeg:
				r[d] = -r[a]
			case CopyFloat:
				r[d] = r[a]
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
			if (r[g.A] < r[g.B]) != (g.Op == JumpFLt) {
				if in.guards == 1 {
					continue
				}
				g = in.cmp[1]
				offset++
				if (r[g.A] < r[g.B]) != (g.Op == JumpFLt) {
					continue
				}
			}
			return int(g.D), remaining - in.cost - offset, count
		}
		remaining -= trace.cost
		count++
		if count >= limit {
			return end + 1, remaining, count
		}
	}

	return start, remaining, count
}
