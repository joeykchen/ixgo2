package vm

// RegisterSetSize limits the fixed-size dataflow analysis at link time.
// Larger frames use a full reset at runtime.
const RegisterSetSize = 512

// RegisterSet tracks the registers of a single frame.
type RegisterSet [RegisterSetSize / 64]uint64

func bitPosition(index int) (int, uint64) {
	return index / 64, uint64(1) << (index % 64)
}

func registerBit(r uint16) (int, uint64) { return bitPosition(int(r)) }

func (s *RegisterSet) Add(r uint16) {
	word, bit := registerBit(r)
	s[word] |= bit
}

func (s *RegisterSet) Has(r uint16) bool {
	word, bit := registerBit(r)
	return s[word]&bit != 0
}

// Writes describes a contiguous range of full writes followed by partial
// writes. Only a full write can discard a previous register value.
type Writes struct {
	First         uint16
	Full, Partial int
}

// RegisterEffects reports the reads and writes of an ordinary instruction.
// The scheduler supplies the effects of host and extension instructions.
func (in Instruction) RegisterEffects(read func(uint16)) (Writes, bool) {
	d, a, b := in.Op.operands()
	if a == register {
		read(in.A)
	}
	if b == register {
		read(in.B)
	}
	if in.pairedCopy() {
		read(in.B - 1)
	}
	if in.Op.isLoop() {
		return Writes{First: in.A, Partial: 1}, true
	}
	if d == register {
		return Writes{First: in.D, Full: 1}, true
	}
	return Writes{}, d != noIndex
}

func (in Instruction) pairedCopy() bool {
	return in.Op.IsCopy() && in.B != 0
}

// RegisterOnly excludes globals, host calls and scheduler operations. Unlike
// LocalValue it allows branches, allocation and faults within the frame.
func (op ExecOpcode) RegisterOnly() bool {
	d, a, b := op.operands()
	return d != noIndex && d != global && a != global && b != global
}

// IsJump reports whether D is an explicit branch target.
func (op ExecOpcode) IsJump() bool {
	d, _, _ := op.operands()
	return d == target
}

// BranchTarget returns the alternate successor or -1 when there is no branch.
// At a budget boundary a fused copy can also execute one instruction at a time.
func (in Instruction) BranchTarget(pc int) int {
	if in.Op.IsJump() {
		return int(in.D)
	}
	if in.pairedCopy() {
		return pc + 2
	}
	return -1
}

// JumpTargets marks entries that can be reached by skipping instructions.
func JumpTargets(code []Instruction) []bool {
	targets := make([]bool, len(code)+1)
	for pc, in := range code {
		if dst := in.BranchTarget(pc); dst >= 0 && dst < len(targets) {
			targets[dst] = true
		}
	}
	return targets
}

// AssignmentStep describes a contiguous write and its successors.
// A negative Target means no branch. Stop suppresses fallthrough.
type AssignmentStep struct {
	In            RegisterSet
	Target        int
	Dst, Width    uint16
	Stop, Reached bool
}

// AnalyzeAssignments records which registers are initialized at each reachable
// instruction. Joins keep only writes common to every incoming path.
func AnalyzeAssignments(steps []AssignmentStep, initial RegisterSet) {
	if len(steps) == 0 {
		return
	}
	steps[0].In, steps[0].Reached = initial, true
	for changed := true; changed; {
		changed = false
		for pc := range steps {
			s := &steps[pc]
			if !s.Reached {
				continue
			}
			out := s.In
			for j := range s.Width {
				out.Add(s.Dst + j)
			}
			// A forward change is picked up later in this same pass.
			if dst := s.Target; dst >= 0 && dst < len(steps) {
				if steps[dst].merge(out) && dst <= pc {
					changed = true
				}
			}
			if !s.Stop && pc+1 < len(steps) {
				steps[pc+1].merge(out)
			}
		}
	}
}

func (s *AssignmentStep) merge(out RegisterSet) (changed bool) {
	if !s.Reached {
		s.In, s.Reached = out, true
		return true
	}
	for i, old := range s.In {
		if v := old & out[i]; v != old {
			s.In[i], changed = v, true
		}
	}
	return changed
}

// DeadAfter reports whether the current value can be discarded at start.
// The inspector reports reads and unknown effects as live. A full overwrite
// ends the path. Branches follow the same rules as AssignmentStep.
func DeadAfter(n, start int, inspect func(pc int) (target int, stop, live bool)) bool {
	if start >= n {
		return true
	}
	visited := make([]uint64, (n+63)/64)
	work := make([]int, 1, min(n, 16))
	work[0] = start
	for len(work) > 0 {
		pc := work[len(work)-1]
		work = work[:len(work)-1]
		for ; pc < n; pc++ {
			word, bit := bitPosition(pc)
			if visited[word]&bit != 0 {
				break
			}
			visited[word] |= bit
			target, stop, live := inspect(pc)
			if live {
				return false
			}
			if target >= 0 {
				work = append(work, target)
			}
			if stop {
				break
			}
		}
	}
	return true
}
