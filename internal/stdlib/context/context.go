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
func (n *node) Value(key any) any           { return lookup(n, key) }
func (v *valueCtx) Value(key any) any       { return lookup(v, key) }

// Walk built-in links without adding a VM frame per value.
func lookup(parent Context, key any) any {
	for parent != nil {
		switch p := parent.(type) {
		case *valueCtx:
			if key == p.key {
				return p.value
			}
			parent = p.Context
		case *node:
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

func unwrap(parent Context) *node {
	checkParent(parent)
	for {
		switch p := parent.(type) {
		case *valueCtx:
			parent = p.Context
		case *node:
			return p
		default:
			panic("context: unsupported parent implementation")
		}
	}
}

func WithoutCancel(parent Context) Context {
	checkParent(parent)
	return &node{parent: parent, state: background.state}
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
	checkParent(parent)
	if key == nil {
		panic("nil key")
	}
	// Reject uncomparable dynamic keys at construction, not on retrieval.
	_ = key == key
	return &valueCtx{parent, key, value}
}
