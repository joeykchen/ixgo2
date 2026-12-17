//go:build ignore

package main

import (
	"bytes"

	"github.com/goplus/ixgo"
)

func run(image []byte, n int) float64 {
	c := ixgo.NewContext(mode | ixgo.EnableBytecodeDispatch)
	return frame(must(c.LoadBytecode(bytes.NewReader(image), true)), n)
}
