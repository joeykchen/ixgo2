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
	state  any
	parent Context
}

type valueCtx struct {
	Context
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

func Background() Context                   { return background }
func TODO() Context                         { return todo }
func (n *node) Deadline() (time.Time, bool) { return deadline(n.state) }
func (n *node) Done() <-chan struct{}       { return done(n.state) }
func (n *node) Err() error                  { return reason(n.state) }
func (n *node) Value(key any) any {
	if n.parent == nil {
		return nil
	}
	return n.parent.Value(key)
}
func (v *valueCtx) Value(key any) any {
	if key == v.key {
		return v.value
	}
	return v.Context.Value(key)
}

func unwrap(parent Context) *node {
	if parent == nil {
		panic("cannot create context from nil parent")
	}
	if v, ok := parent.(*valueCtx); ok {
		return unwrap(v.Context)
	}
	n, ok := parent.(*node)
	if !ok {
		panic("context: unsupported parent implementation")
	}
	return n
}

func child(p Context, state any) (Context, CancelFunc) {
	return &node{parent: p, state: state}, func() { cancel(state) }
}
func WithCancel(parent Context) (Context, CancelFunc) {
	p := unwrap(parent)
	return child(parent, derive(p.state))
}
func WithDeadline(parent Context, t time.Time) (Context, CancelFunc) {
	p := unwrap(parent)
	return child(parent, until(p.state, t))
}
func WithTimeout(parent Context, d time.Duration) (Context, CancelFunc) {
	return WithDeadline(parent, time.Now().Add(d))
}
func WithValue(parent Context, key, value any) Context {
	if parent == nil {
		panic("cannot create context from nil parent")
	}
	if key == nil {
		panic("nil key")
	}
	// Reject uncomparable dynamic keys at construction, not on retrieval.
	_ = key == key
	return &valueCtx{parent, key, value}
}
