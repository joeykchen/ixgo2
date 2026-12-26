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
type Poll struct {
	Abort    *Interrupt
	Context  context.Context
	Deadline time.Time
	Timed    bool
}

func (p *Poll) Err() error {
	err := p.Context.Err()
	if err == nil && p.Timed && !time.Now().Before(p.Deadline) {
		return context.DeadlineExceeded
	}
	return err
}

func (p *Poll) Stopped() bool {
	if p.Abort != nil && p.Abort.Stopped() {
		return true
	}
	return p.Context != nil && p.Err() != nil
}
