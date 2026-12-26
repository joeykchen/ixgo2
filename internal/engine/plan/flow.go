package plan

import "github.com/joeykchen/ixgo2/internal/vm"

// Window identifies the fixed registers that are preserved across calls.
type Window struct {
	Size, Params int
	Fixed        vm.RegisterSet
}

// ReuseAnalysis shares temporary dataflow storage across functions in one link.
// Results never reference the scratch space.
type ReuseAnalysis struct {
	small [24]vm.AssignmentStep // about 2 KiB on the linker's stack
	large []vm.AssignmentStep
}

// Analyze computes the slots that must be reset before a frame can be reused.
// The engine decodes host and extension operands based on the current link.
// The first callback reports writes, control flow and whether the instruction
// is understood. The second reports reads outside the incoming set.
func (a *ReuseAnalysis) Analyze(frame Window, code []vm.Instruction,
	writes func(vm.Instruction) (vm.Writes, bool, bool),
	unassigned func(vm.Instruction, vm.RegisterSet) vm.RegisterSet,
) ([]uint16, bool) {
	var reset vm.RegisterSet
	initial := frame.Fixed
	for i := range frame.Params {
		initial.Add(uint16(i))
	}
	steps := a.large
	if steps == nil {
		steps = a.small[:]
	}
	if len(code) > len(steps) {
		// Each function overwrites every step, so grow without copying.
		a.large = make([]vm.AssignmentStep, max(len(code), len(steps)+len(steps)/2))
		steps = a.large
	}
	steps = steps[:len(code)]
	for pc, in := range code {
		w, stop, ok := writes(in)
		width := w.Full + w.Partial
		if !ok || width > 0 && int(w.First)+width > frame.Size {
			return nil, false
		}
		for j := range width {
			dst := w.First + uint16(j)
			if frame.Fixed.Has(dst) {
				return nil, false
			}
			if j >= w.Full {
				reset.Add(dst)
			}
		}
		steps[pc] = vm.AssignmentStep{Target: in.BranchTarget(pc), Stop: stop, Dst: w.First, Width: uint16(width)}
	}
	vm.AnalyzeAssignments(steps, initial)
	for pc, in := range code {
		s := &steps[pc]
		if s.Reached {
			missing := unassigned(in, s.In)
			for i, word := range missing {
				reset[i] |= word
			}
		}
	}
	var regs []uint16
	for i := range frame.Size {
		r := uint16(i)
		if reset.Has(r) && !initial.Has(r) {
			regs = append(regs, r)
		}
	}
	return regs, true
}

// GuardMoves traces the receiver backwards over argument moves skipped by
// a guarded return. The window ends with the call and starts after the
// previous fusion. Stop at control flow joins and keep live destinations.
func GuardMoves(code []vm.Instruction, targets []bool, nargs int, dead func(uint16) bool) (recv uint16, moves int) {
	pc := len(code) - 1
	base := code[pc].B
	recv = base
	end := base + uint16(nargs)
	var used vm.RegisterSet
	used.Add(base)
	for q := pc - 1; q >= 0 && !targets[q+1]; q-- {
		m := code[q]
		if m.Op > vm.CopyBool || m.B != 0 || m.D < base || m.D >= end ||
			!dead(m.D) {
			break
		}
		if m.D == recv {
			if m.Op != vm.Move {
				break
			}
			recv = m.A
		} else if used.Has(m.D) {
			break
		}
		used.Add(m.A)
		moves++
	}
	return
}
