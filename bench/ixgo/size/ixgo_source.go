//go:build ignore

package main

import (
	"os"

	"github.com/goplus/ixgo"
)

func run(src []byte, n int) float64 {
	m := mode
	if len(os.Args) == 3 && os.Args[2] == "dispatch" {
		m |= ixgo.EnableBytecodeDispatch
	}
	return frame(must(ixgo.NewContext(m).LoadInterp("frame.go", src)), n)
}
