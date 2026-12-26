package engine

import (
	"fmt"
	"math"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func (p *Program) prepare(i *Instance, first int) {
	i.installProgram(p)
	if p.code.Finalizers && i.finalizers == nil {
		i.finalizers = newFinalizerQueue()
	}
	if len(p.code.Aggregates) == 0 && len(p.code.Embedded) == 0 {
		return
	}
	for index, t := range p.code.Aggregates {
		if int(index) >= first {
			i.globals[index] = storage.Copy(t.zero)
		}
	}
	for _, file := range p.code.Embedded {
		g := file.Target
		if int(g.Index) < first {
			continue
		}
		if file.Tree != nil {
			i.globals[g.Index].X.(Fields)[0].X = file.Tree
		} else if g.Kind == ByteSlice {
			i.globals[g.Index].X = []byte(file.Data)
		} else {
			i.globals[g.Index] = vm.Str(file.Data)
		}
	}
}

// SessionGlobalCount includes unnamed slots allocated by failed initializers.
// New inputs must append after them even if an escaped value is their only user.
func SessionGlobalCount(i *Instance) int {
	if i == nil {
		return 0
	}
	return len(i.globals)
}

// Global pointers must not move when later inputs add variables. Reserve
// the full slot range only once addresses can escape from this session.
func ExtendSession(i *Instance, p *Program, budget int) (session *Instance, err error) {
	if i == nil {
		// A host may retain a callback even when the first input fails.
		// Its private instance must keep the callback's program.
		i = &Instance{config: instanceLimits{Budget: DefaultBudget}}
	} else {
		prev := i.program
		defer func() {
			if session == nil {
				// Roll back names even if an observer panics. Writes may
				// retain pointers or closures reading new slots by index.
				i.installProgram(prev)
			}
		}()
	}
	first, capacity := len(i.globals), p.code.GlobalCount
	if cap(i.globals) < math.MaxUint16 && (p.code.Symbols != nil || p.takesGlobalAddress()) {
		capacity = math.MaxUint16
	}
	i.globals = slices.Grow(i.globals, capacity-first)[:p.code.GlobalCount]
	p.prepare(i, first)
	i.config.InitBudget = budget
	if err := i.initialize(true, returnExit); err != nil {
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

func (p *Program) lookupGlobal(name string) (Variable, bool) {
	v, ok := p.code.Globals[p.code.Symbols.Key(name)]
	return v, ok
}

func (i *Instance) Global(name string) (Value, bool) {
	v, ok := i.program.lookupGlobal(name)
	if !ok || v.Kind.ScriptOnly() {
		return Value{}, false
	}
	value, err := i.expose(storage.Read(i.globals[v.Index]), v.Kind)
	if s := i.program.code.Exports; s != nil && err == nil {
		s.tag(&value, nil, int(v.Index))
	}
	return value, err == nil
}

func (i *Instance) SetGlobal(name string, value Value) error {
	v, ok := i.program.lookupGlobal(name)
	if !ok {
		return fmt.Errorf("unknown global %q", name)
	}
	if v.Kind.ScriptOnly() {
		return fmt.Errorf("%s globals are script-only", v.Kind)
	}
	if v.Kind == Callable {
		return fmt.Errorf("setting script functions from the host is unsupported")
	}
	if !v.Kind.accepts(value.k) {
		return fmt.Errorf("%s: expected %s, got %s", name, v.Kind, value.k)
	}
	storage.Store(&i.globals[v.Index], i.inputSlot(value))
	return nil
}
