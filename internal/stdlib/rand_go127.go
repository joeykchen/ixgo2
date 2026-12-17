//go:build go1.27

package stdlib

import "sync"

func init() {
	const path = "math/rand/v2"
	base := sources[path]
	sources[path] = sync.OnceValue(func() string {
		return base() + `
func (r *Rand) N[T intType](n T) T { return bounded(r,n,"N") }
`
	})
}
