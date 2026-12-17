// Package bridge delegates the cryptographic operations to Go.
package bridge

import (
	"crypto/hkdf"
	"crypto/pbkdf2"
	"crypto/sha256"
	"hash"
)

func New(size any) any {
	switch size {
	case sha256.Size224:
		return sha256.New224()
	case sha256.Size:
		return sha256.New()
	}
	panic("crypto: unsupported digest size")
}
func Write(h, p any) (any, error) { return h.(hash.Hash).Write(p.([]byte)) }
func Sum(h, p any) (any, error)   { return h.(hash.Hash).Sum(p.([]byte)), nil }
func Reset(h any) any             { h.(hash.Hash).Reset(); return nil }
func Size(h any) any              { return h.(hash.Hash).Size() }
func BlockSize(h any) any         { return h.(hash.Hash).BlockSize() }

func factory(newHash func() any) func() hash.Hash {
	return func() hash.Hash { return newHash().(hash.Hash) }
}

// The argument slice is local to the call. Its first two slots hold
// the result and error after the synchronous native operation.
func Extract(h func() any, a []any) {
	a[0], a[1] = hkdf.Extract(factory(h), a[0].([]byte), a[1].([]byte))
}
func Expand(h func() any, a []any) {
	a[0], a[1] = hkdf.Expand(factory(h), a[0].([]byte), a[1].(string), a[2].(int))
}
func Key(h func() any, a []any) {
	a[0], a[1] = hkdf.Key(factory(h), a[0].([]byte), a[1].([]byte), a[2].(string), a[3].(int))
}
func PBKDF2(h func() any, a []any) {
	a[0], a[1] = pbkdf2.Key(factory(h), a[0].(string), a[1].([]byte), a[2].(int), a[3].(int))
}
