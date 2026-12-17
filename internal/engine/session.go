package engine

import (
	"math"
	"slices"
)

func ProgramOf(i *Instance) *Program { return i.program }

// Global pointers must not move when later inputs add variables. Reserve
// the full slot range only once addresses can escape from this session.
func ExtendSession(i *Instance, p *Program, budget int) (*Instance, error) {
	if i == nil {
		i = &Instance{}
	}
	prev, old := i.program, i.globals
	capacity := p.code.GlobalCount
	if cap(old) < math.MaxUint16 && (p.code.Symbols != nil || p.takesGlobalAddress()) {
		capacity = math.MaxUint16
	}
	i.globals = slices.Grow(old, capacity-len(old))[:p.code.GlobalCount]
	clear(i.globals[len(old):])
	i.program = p
	p.prepare(i, len(old))
	if err := i.initialize(budget, true, returnExit); err != nil {
		// Drop only the failed declarations. Earlier code may already
		// have written live globals in the grown backing array.
		clear(i.globals[len(old):])
		i.program, i.globals = prev, i.globals[:len(old)]
		return nil, err
	}
	return i, nil
}

func (p *Program) takesGlobalAddress() bool {
	for _, fn := range p.code.Funcs {
		for _, in := range fn.Code {
			if in.Op == OpGlobalAddr {
				return true
			}
		}
	}
	return false
}
