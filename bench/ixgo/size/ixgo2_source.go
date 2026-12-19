//go:build ignore

package main

import "github.com/joeykchen/ixgo2/compiler"

func run(src []byte, n int) float64 {
	return frame(must(compiler.Compile("frame.go", string(src), nil)), n)
}
