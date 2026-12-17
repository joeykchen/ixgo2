// This package runs both natively and as a script.
package sample

import (
	"crypto/hkdf"
	"crypto/pbkdf2"
	"crypto/sha256"
	"hash"
)

var Calls int

func check(b []byte, err error) string {
	if err != nil {
		panic(err)
	}
	return string(b)
}

func Sample() string {
	Calls = 0
	factory := func() hash.Hash { Calls++; return sha256.New() }
	input, salt := []byte("example"), []byte("salt")
	prk, err := hkdf.Extract(factory, input, nil)
	if err != nil {
		panic(err)
	}
	a := check(hkdf.Expand(factory, prk, "info", 64))
	b := check(hkdf.Key(factory, input, salt, "info", 33))
	c := check(pbkdf2.Key(factory, "example", salt, 2, 32))
	return a + b + c
}

func Digest() string {
	h := sha256.New224()
	if h.Size() != sha256.Size224 || h.BlockSize() != sha256.BlockSize {
		panic("size")
	}
	if n, err := h.Write([]byte("example")); n != 7 || err != nil {
		panic("write")
	}
	b := h.Sum([]byte("a"))
	h.Reset()
	sum224 := sha256.Sum224([]byte("example"))
	sum256 := sha256.Sum256([]byte("example"))
	return string(h.Sum(b)) + string(sum224[:]) + string(sum256[:])
}

func Invalid() string {
	_, err := hkdf.Key(sha256.New224, []byte("example"), nil, "info", 256*sha256.Size224)
	if err == nil {
		panic("accepted invalid length")
	}
	return err.Error()
}

var Visits int

func Slow() {
	_, _ = hkdf.Extract(func() hash.Hash {
		for range 32 {
			Visits++
		}
		return sha256.New()
	}, nil, nil)
}
