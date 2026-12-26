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
// Each handler keeps one idle stack. Overlapping invocations bind their own
// stacks. Returning from the handler leaves no suspended call to manage.
func (r Runner) Bind(name string) (func(...Value) (Value, error), error) {
	if r.Instance == nil {
		return nil, errors.New("ixgo2: runner requires an instance")
	}
	if r.Budget < 0 {
		return nil, errors.New("ixgo2: negative runner budget")
	}
	idle, err := r.handle(name)
	if err != nil {
		return nil, err
	}
	return func(args ...Value) (Value, error) {
		f := idle
		if f == nil {
			var err error
			f, err = r.handle(name)
			if err != nil {
				return Value{}, err
			}
		}
		idle = nil
		// Retain the VM stop reason even when Wait returns a different
		// error or unwinds the scheduler.
		var stop error
		defer func() {
			if engine.IsSuspension(stop) {
				f.Cancel()
			}
			if idle == nil {
				idle = f
			} else {
				f.Release()
			}
		}()
		result, reason := r.invoke(f, &stop, args...)
		return result, reason
	}, nil
}

func (r Runner) invoke(f *Func, stop *error, args ...Value) (Value, error) {
	result, reason := f.Call(args...)
	*stop = reason
	for r.Wait != nil && engine.IsSuspension(reason) {
		if err := r.Wait(reason); err != nil {
			return Value{}, err
		}
		result, reason = f.Resume()
		*stop = reason
	}
	return result, reason
}

func (r Runner) handle(name string) (*Func, error) {
	f, err := r.Instance.Bind(name)
	if err != nil {
		return nil, err
	}
	if r.Budget != 0 {
		f.Budget = r.Budget
	}
	f.PropagateHostPanics = r.PropagateHostPanics
	return f, nil
}
