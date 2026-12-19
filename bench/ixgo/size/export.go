//go:build ignore

// This unmeasured tool generates both images on their execution target.
package main

import (
	"os"
	"path/filepath"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/bench/ixgo/internal/snapshot"
	"github.com/joeykchen/ixgo2/bench/workload"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func main() {
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(os.Args[1], name), b, 0600); err != nil {
			panic(err)
		}
	}
	write("frame.go", []byte(workload.Numeric))
	ctx := ixgo.NewContext(ixgo.EnableCachedReg | ixgo.SupportMultipleInterp | ixgo.EnableBytecodeDispatch)
	i := must(ctx.LoadInterp("frame.go", workload.Numeric))
	write("ixgo.bin", must(must(snapshot.Export(i)).MarshalBinary()))
	p := must(compiler.Compile("frame.go", workload.Numeric, nil))
	write("ixgo2.bin", must(x.MarshalBytecode(p)))
}
