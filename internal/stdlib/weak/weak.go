// Package weak provides comparable, non-owning references to script objects.
package weak

type Pointer[T any] struct {
	_   [0]*T // Keep distinct instantiations non-convertible.
	ref any
}

var weaken func(any) any
var strengthen func(any) any

func Make[T any](p *T) Pointer[T] {
	if p == nil {
		return Pointer[T]{}
	}
	return Pointer[T]{ref: weaken(p)}
}

func (p Pointer[T]) Value() *T {
	v, _ := strengthen(p.ref).(*T)
	return v
}
