package plan

import "github.com/joeykchen/ixgo2/internal/vm"

// Window identifies the fixed registers that are preserved across calls.
type Window struct {
	Size, Params int
	Fixed        vm.RegisterSet
}

// ReuseAnalysis shares scratch space across functions in one link.
// The returned reset list never refers to this storage.
type ReuseAnalysis struct {
	assigned, reset vm.RegisterSet
	reached         bool
	small           [24]incoming
	large           []incoming
}

// Read records a source operand before the instruction's writes take effect.
func (a *ReuseAnalysis) Read(src uint16) {
	if a.reached && !a.assigned.Has(src) {
		a.reset.Add(src)
	}
}

type incoming struct {
	assigned      vm.RegisterSet
	seen, pending bool
}

// A register must be assigned on every path. Revisit the instruction only
// when a new path removes an assignment or makes it reachable.
func (s *incoming) merge(out vm.RegisterSet) {
	if !s.seen {
		s.assigned, s.seen, s.pending = out, true, true
		return
	}
	for i, old := range s.assigned {
		if v := old & out[i]; v != old {
			s.assigned[i], s.pending = v, true
		}
	}
}

func (a *ReuseAnalysis) buffer(n int) []incoming {
	buf := a.large
	if buf == nil {
		buf = a.small[:]
	}
	if n > len(buf) {
		a.large = make([]incoming, max(n, 3*len(buf)/2))
		return a.large[:n]
	}
	clear(buf[:n])
	return buf[:n]
}

// Analyze computes the registers to clear before reusing a frame. The decoder
// calls Read for each source, then reports the writes, whether fallthrough stops
// and whether the instruction is understood.
func (a *ReuseAnalysis) Analyze(frame Window, code []vm.Instruction,
	decode func(vm.Instruction) (vm.Writes, bool, bool),
) ([]uint16, bool) {
	initial := frame.Fixed
	for i := range frame.Params {
		initial.Add(uint16(i))
	}
	a.assigned, a.reset, a.reached = initial, vm.RegisterSet{}, true
	var inputs []incoming
	n := len(code)
	base := n // inputs[0] corresponds to code[base]
	for start := 0; start < n; {
		next := n // earliest changed input already passed in this scan
		for pc := start; pc < n; pc++ {
			if pc >= base {
				s := &inputs[pc-base]
				a.reached = s.pending
				if a.reached {
					a.assigned, s.pending = s.assigned, false
				} else if start != 0 {
					continue
				}
			}
			// The first pass also checks unreachable instructions. Unknown
			// effects and writes to fixed slots always rule out reuse.
			in := code[pc]
			w, stop, ok := decode(in)
			width := w.Full + w.Partial
			if !ok || width > 0 && int(w.First)+width > frame.Size {
				return nil, false
			}
			for j := range width {
				dst := w.First + uint16(j)
				if frame.Fixed.Has(dst) {
					return nil, false
				}
				a.assigned.Add(dst)
				if j >= w.Full {
					a.reset.Add(dst)
				}
			}
			if !a.reached {
				continue
			}
			a.reached = !stop
			dst := in.BranchTarget(pc)
			// All paths share the prefix up to the first forward branch.
			// Edges back into it cannot remove assignments.
			if dst > pc && dst < n && inputs == nil {
				base = pc + 1
				inputs = a.buffer(n - base)
			}
			if dst >= base && dst < n {
				s := &inputs[dst-base]
				s.merge(a.assigned)
				if dst < pc && s.pending {
					next = min(next, dst)
				}
			}
			if inputs != nil && a.reached && pc+1 < n {
				inputs[pc+1-base].merge(a.assigned)
			}
		}
		start = next
	}
	var regs []uint16
	for i := range frame.Size {
		r := uint16(i)
		if a.reset.Has(r) && !initial.Has(r) {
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
		if !m.Op.IsCopy() || m.B != 0 || m.D < base || m.D >= end ||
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
