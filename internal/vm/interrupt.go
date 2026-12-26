package vm

import (
	"context"
	"sync/atomic"
	"time"
)

// Interrupt is a stop signal shared by an instance's tasks.
// Ordinary calls need only an atomic load. Only a blocked task allocates
// a channel to include in its select.
type Interrupt struct {
	state atomic.Pointer[chan struct{}]
}

var stopped = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

func (s *Interrupt) Stop() {
	if p := s.state.Swap(&stopped); p != nil && p != &stopped {
		close(*p)
	}
}

func (s *Interrupt) Stopped() bool { return s.state.Load() == &stopped }

// Reset starts a new run after all waiters from the old run have left.
func (s *Interrupt) Reset() bool { return s.state.CompareAndSwap(&stopped, nil) }

func (s *Interrupt) Done() <-chan struct{} {
	if p := s.state.Load(); p != nil {
		return *p
	}
	ch := make(chan struct{})
	if s.state.CompareAndSwap(nil, &ch) {
		return ch
	}
	return *s.state.Load()
}

// Poll belongs to one invocation. All workers share the same deadline
// snapshot, including on Wasm where a busy event loop can delay timers.
// A non-nil Poll requires Abort. Standalone frames can pass a nil poll.
type Poll struct {
	Abort     *Interrupt
	Discarded int // unused budget from an interrupted VM frame
	ctx       context.Context
	deadline  time.Time
	timed     bool
}

// discardBudget forces the dispatch loop to return without counting unused
// units as work. Poll belongs to one scheduler entry.
func (p *Poll) discardBudget(left *int) {
	p.Discarded, *left = *left, 0
}

// Watch snapshots a non-nil context once per scheduler entry.
func (p *Poll) Watch(ctx context.Context) {
	p.ctx = ctx
	p.deadline, p.timed = ctx.Deadline()
}

// Err requires a context installed by Watch. The caller gives
// the independent instance interrupt precedence over this error.
func (p *Poll) Err() error {
	err := p.ctx.Err()
	if err == nil && p.timed && !time.Now().Before(p.deadline) {
		return context.DeadlineExceeded
	}
	return err
}

// Keep the interrupt-only check inline at host boundaries.
func (p *Poll) Stopped() bool {
	return p.Abort.state.Load() == &stopped || p.ctx != nil && p.canceled()
}

func (p *Poll) canceled() bool {
	if !p.timed {
		return p.ctx.Err() != nil
	}
	return p.Err() != nil
}
