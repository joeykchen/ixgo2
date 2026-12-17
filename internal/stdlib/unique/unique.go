// Package unique exposes canonical handles for comparable script values.
package unique

type cell[T comparable] struct {
	key   any // Box for script map equality while preserving the typed value below.
	value T
}

type Handle[T comparable] struct{ p *cell[T] }

var newPool func() any
var intern func(any, any) any
var pool = newPool()

func Make[T comparable](v T) Handle[T] {
	c := cell[T]{key: v, value: v}
	return Handle[T]{p: intern(pool, any(&c)).(*cell[T])}
}

func (h Handle[T]) Value() T { return h.p.value }
