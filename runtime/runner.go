package runtime

import (
	"errors"

	"github.com/joeykchen/ixgo2/internal/engine"
)

// Runner binds recurring calls on one instance. A handler runs synchronously
// until completion or cancellation. Serialize access to the instance, including
// while waiting. A host function or Wait may reenter a handler on its own stack.
type Runner struct {
	Instance            *Instance
	Budget              int // Per call and resume. Zero inherits the instance budget.
	PropagateHostPanics bool

	// Wait receives ErrYield, ErrBudget or ErrWouldBlock. Return nil to
	// resume, or an error to cancel and return that error to the caller.
	// A nil Wait cancels and returns the original suspension error.
	Wait func(reason error) error
}

// Bind resolves name before registration and snapshots the runner settings.
// Each handler allocates a stack on first use and keeps one idle stack.
// Overlapping invocations use independent stacks. Returning from the handler
// leaves no suspended call to manage.
func (r Runner) Bind(name string) (func(...Value) (Value, error), error) {
	if r.Instance == nil {
		return nil, errors.New("ixgo2: runner requires an instance")
	}
	if r.Budget < 0 {
		return nil, errors.New("ixgo2: negative runner budget")
	}
	entry, err := engine.ResolveEntry(r.Instance, name)
	if err != nil {
		return nil, err
	}
	h := &handler{Runner: r, entry: entry}
	return h.call, nil
}

type handler struct {
	Runner
	entry *engine.Function
	idle  *Func
}

func (h *handler) call(args ...Value) (Value, error) {
	f := h.idle
	if f == nil {
		f = engine.NewFunc(h.Instance, h.entry)
		if h.Budget != 0 {
			f.Budget = h.Budget
		}
		f.PropagateHostPanics = h.PropagateHostPanics
	} else {
		h.idle = nil
	}
	// Retain the VM stop reason even when Wait returns a different
	// error or unwinds the scheduler.
	var stop error
	defer func() {
		if engine.IsSuspension(stop) {
			f.Cancel()
		}
		if h.idle == nil {
			h.idle = f
		} else {
			f.Release()
		}
	}()
	result, stop := f.Call(args...)
	for h.Wait != nil && engine.IsSuspension(stop) {
		if err := h.Wait(stop); err != nil {
			return Value{}, err
		}
		result, stop = f.Resume()
	}
	return result, stop
}
