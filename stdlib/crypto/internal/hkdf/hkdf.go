package hkdf

import (
	"hash"

	"github.com/joeykchen/ixgo2/stdlib/crypto/internal/bridge"
	"github.com/joeykchen/ixgo2/stdlib/crypto/internal/digest"
)

func Extract[H hash.Hash](h func() H, secret, salt []byte) ([]byte, error) {
	a := []any{secret, salt}
	bridge.Extract(digest.Factory(h), a)
	return digest.Result(a)
}

func Expand[H hash.Hash](h func() H, prk []byte, info string, keyLength int) ([]byte, error) {
	a := []any{prk, info, keyLength}
	bridge.Expand(digest.Factory(h), a)
	return digest.Result(a)
}

func Key[H hash.Hash](h func() H, secret, salt []byte, info string, keyLength int) ([]byte, error) {
	a := []any{secret, salt, info, keyLength}
	bridge.Key(digest.Factory(h), a)
	return digest.Result(a)
}
