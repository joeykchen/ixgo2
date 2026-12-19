//go:build ignore

package main

import x "github.com/joeykchen/ixgo2/runtime"

func run(image []byte, n int) float64 {
	return frame(must(x.LoadBytecode(image)), n)
}
