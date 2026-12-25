// Package context wraps the host's cancellation tree. Values and parent
// links live entirely inside the instance, never in host timer callbacks.
package context

import "time"

type Context interface {
	Deadline() (time.Time, bool)
	Done() <-chan struct{}
	Err() error
	Value(any) any
}

type CancelFunc func()

type node struct {
	state           any
	parent          Context
	inheritDeadline bool
}

type valueCtx struct {
	Context    // Delegate non-value methods directly to the first non-value parent.
	prev       *valueCtx
	key, value any
}

var root func(bool) any
var derive func(any) any
var until func(any, time.Time) any
var done func(any) <-chan struct{}
var reason func(any) error
var deadline func(any) (time.Time, bool)
var cancel func(any)

var background = &node{state: root(false)}
var todo = &node{state: root(true)}

func Background() Context { return background }
func TODO() Context       { return todo }
func (n *node) Deadline() (time.Time, bool) {
	if n.inheritDeadline {
		return n.parent.Deadline()
	}
	return deadline(n.state)
}
func (n *node) Done() <-chan struct{} { return done(n.state) }
func (n *node) Err() error            { return reason(n.state) }
func (n *node) Value(key any) any     { return lookup(n, key) }
func (v *valueCtx) Value(key any) any { return lookup(v, key) }

// Walk built-in links without adding a VM frame per value.
func lookup(parent Context, key any) any {
	for parent != nil {
		switch p := parent.(type) {
		case *valueCtx:
			parent = p.Context
			for ; p != nil; p = p.prev {
				if key == p.key {
					return p.value
				}
			}
		case *node:
			if key == &stateKey {
				return p
			}
			parent = p.parent
		default:
			return parent.Value(key)
		}
	}
	return nil
}

func checkParent(parent Context) {
	if parent == nil {
		panic("cannot create context from nil parent")
	}
}

// Delegating wrappers can share a native cancellation tree only when they
// forward its Done channel. Never call script code from a native timer.
var stateKey int

func parentState(parent Context) any {
	if v, ok := parent.(*valueCtx); ok {
		parent = v.Context
	}
	if n, ok := parent.(*node); ok {
		return n.state
	}
	ch := parent.Done()
	if ch == nil {
		return background.state
	}
	if n, ok := parent.Value(&stateKey).(*node); ok && n.Done() == ch {
		return n.state
	}
	panic("context: cannot propagate a custom Done channel")
}

// WithoutCancel retains values and starts a new cancellation tree.
func WithoutCancel(parent Context) Context {
	checkParent(parent)
	return &node{parent: parent, state: background.state}
}

func child(parent Context, state any, inherit bool) (Context, CancelFunc) {
	return &node{parent: parent, state: state, inheritDeadline: inherit}, func() { cancel(state) }
}

func WithCancel(parent Context) (Context, CancelFunc) {
	checkParent(parent)
	return child(parent, derive(parentState(parent)), true)
}

func WithDeadline(parent Context, t time.Time) (Context, CancelFunc) {
	checkParent(parent)
	if cur, ok := parent.Deadline(); ok && cur.Before(t) {
		return WithCancel(parent)
	}
	return child(parent, until(parentState(parent), t), false)
}

func WithTimeout(parent Context, d time.Duration) (Context, CancelFunc) {
	return WithDeadline(parent, time.Now().Add(d))
}

func WithValue(parent Context, key, value any) Context {
	checkParent(parent)
	if key == nil {
		panic("nil key")
	}
	// Reject uncomparable dynamic keys at construction, not on retrieval.
	_ = key == key
	prev, _ := parent.(*valueCtx)
	if prev != nil {
		parent = prev.Context
	}
	return &valueCtx{parent, prev, key, value}
}
