package image_test

import (
	"fmt"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func BenchmarkImageFiles(b *testing.B) {
	files := make(map[string]string)
	for j := range 256 {
		files[fmt.Sprintf("f%03d.go", j)] = fmt.Sprintf("package main\nfunc F%d(i int) int {return i+%d}\n", j, j)
	}
	p, err := compiler.CompileFiles(files, nil)
	if err != nil {
		b.Fatal(err)
	}
	for _, entries := range []bool{false, true} {
		name := "All"
		if entries {
			name = "Entry"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			var data []byte
			for b.Loop() {
				if entries {
					data, err = x.MarshalEntryPoints(p, "F255")
				} else {
					data, err = x.MarshalBytecode(p)
				}
				if err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(data)), "bytes/image")
		})
	}
}
