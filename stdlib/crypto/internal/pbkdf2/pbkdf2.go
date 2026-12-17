package pbkdf2

import (
	"hash"

	"github.com/goplus/ixgo2/stdlib/crypto/internal/bridge"
	"github.com/goplus/ixgo2/stdlib/crypto/internal/digest"
)

func Key[H hash.Hash](h func() H, password string, salt []byte, iter, keyLength int) ([]byte, error) {
	a := []any{password, salt, iter, keyLength}
	bridge.PBKDF2(digest.Factory(h), a)
	return digest.Result(a)
}
