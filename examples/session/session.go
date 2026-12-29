// Package session demonstrates a single-entry host. Reuse the program across
// runs and give each event queue a fresh Session. Serialize Advance and Close
// even when the event loop switches OS threads.
package session

import x "github.com/joeykchen/ixgo2/runtime"

// Session owns a single Step invocation. KeepWorkers is disabled.
type Session struct {
	instance *x.Instance
	step     *x.Func
	pending  bool
}

// Open checks for Step before init. A failed bind disables callbacks from init.
func Open(p *x.Program) (*Session, error) {
	return x.Instantiate(x.Execution{Code: p}, "Step", func(i *x.Instance) (*Session, error) {
		step, err := i.Bind("Step")
		if err != nil {
			return nil, err
		}
		return &Session{instance: i, step: step}, nil
	})
}

// Advance starts Step or resumes it. The host supplies another time slice
// after ErrBudget, another frame after ErrYield, or input after ErrWouldBlock.
func (s *Session) Advance() (x.Value, error) {
	if s.step == nil {
		return x.Value{}, x.ErrReleased
	}
	var v x.Value
	var err error
	if s.pending {
		v, err = s.step.Resume()
	} else {
		v, err = s.step.Call()
	}
	s.pending = err == x.ErrYield || err == x.ErrBudget || err == x.ErrWouldBlock
	return v, err
}

// Close runs after the current event has returned. Invalidate queued events
// before canceling a parked host, whose defers may themselves trigger events.
func (s *Session) Close() error {
	if s.step == nil {
		return nil
	}
	f := s.step
	s.instance.Abort()
	*s = Session{}
	if err := f.Cancel(); err != nil {
		return err
	}
	return f.Release()
}
