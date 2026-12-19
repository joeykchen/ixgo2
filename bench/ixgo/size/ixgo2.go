//go:build ignore

package main

import x "github.com/joeykchen/ixgo2/runtime"

func frame(p *x.Program, n int) float64 {
	f := must(must(p.New()).Bind("Frame"))
	defer f.Release()
	return must(f.Call(x.Int(n))).Float()
}
