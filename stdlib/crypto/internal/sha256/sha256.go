package sha256

import (
	"hash"

	"github.com/joeykchen/ixgo2/stdlib/crypto/internal/digest"
)

const (
	Size      = 32
	Size224   = 28
	BlockSize = 64
)

func New() hash.Hash    { return digest.New(Size) }
func New224() hash.Hash { return digest.New(Size224) }

func Sum256(data []byte) [Size]byte {
	h := New()
	h.Write(data)
	return [Size]byte(h.Sum(nil))
}

func Sum224(data []byte) [Size224]byte {
	h := New224()
	h.Write(data)
	return [Size224]byte(h.Sum(nil))
}
