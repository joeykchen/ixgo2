//go:build ignore

package main

import "github.com/goplus/ixgo"

const mode = ixgo.EnableCachedReg | ixgo.SupportMultipleInterp

func frame(i *ixgo.Interp, n int) float64 {
	defer i.UnsafeRelease()
	if err := i.RunInit(); err != nil {
		panic(err)
	}
	return must(i.RunFunc("Frame", n)).(float64)
}
