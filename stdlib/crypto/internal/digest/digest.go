// Package digest keeps native hash state opaque to scripts.
package digest

import (
	"hash"

	"github.com/joeykchen/ixgo2/stdlib/crypto/internal/bridge"
)

type digest struct{ state any }

func New(size int) hash.Hash { return &digest{bridge.New(size)} }

func (d *digest) Write(p []byte) (int, error) {
	n, err := bridge.Write(d.state, p)
	return n.(int), err
}
func (d *digest) Sum(p []byte) []byte {
	sum, _ := bridge.Sum(d.state, p)
	return sum.([]byte)
}
func (d *digest) Reset()         { bridge.Reset(d.state) }
func (d *digest) Size() int      { return bridge.Size(d.state).(int) }
func (d *digest) BlockSize() int { return bridge.BlockSize(d.state).(int) }

// The host asks for a new digest on each standard library callback.
func Factory[H hash.Hash](h func() H) func() any {
	return func() any {
		d, ok := any(h()).(*digest)
		if !ok {
			panic("crypto: expected a bound digest")
		}
		return d.state
	}
}

func Result(a []any) ([]byte, error) {
	if a[1] != nil {
		return nil, a[1].(error)
	}
	return a[0].([]byte), nil
}
