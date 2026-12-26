// Package session demonstrates a single-entry host. Reuse the program across
// runs and give each event queue a fresh Session. Serialize Advance and Close
// on one owner, with the same OS thread locking state across suspensions.
package session

import (
	"errors"

	x "github.com/joeykchen/ixgo2/runtime"
)

// Session owns a single Step invocation. KeepWorkers is disabled.
type Session struct {
	instance *x.Instance
	step     *x.Func
	pending  bool
}

// Open initializes a new set of script globals before publishing any events.
// The example registers events after initialization succeeds.
func Open(p *x.Program) (*Session, error) {
	i, err := p.New()
	if err != nil {
		return nil, err
	}
	f, err := i.Bind("Step")
	if err != nil {
		return nil, err
	}
	return &Session{instance: i, step: f}, nil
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
	s.pending = errors.Is(err, x.ErrYield) || errors.Is(err, x.ErrBudget) || errors.Is(err, x.ErrWouldBlock)
	return v, err
}

// Close runs after the current event has returned. Invalidate queued events
// before canceling a parked host, whose defers may themselves trigger events.
func (s *Session) Close() error {
	if s.step == nil {
		return nil
	}
	f := s.step
	s.step = nil
	s.instance.Abort()
	s.instance = nil
	if s.pending {
		if err := f.Cancel(); err != nil {
			return err
		}
	}
	return f.Release()
}
