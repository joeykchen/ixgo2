package image_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Keep the published code fixed while growing the library's signature index.
func BenchmarkCallbackImage(b *testing.B) {
	for _, unused := range []int{0, 256} {
		var src strings.Builder
		src.WriteString("func Run(n int) int { return n+1 }\nfunc Apply(f func(func(int)int)int) int { return f(Run) }\n")
		for j := range unused {
			fmt.Fprintf(&src, "func Unused%d(f func([%d]int)) {}\n", j, j+1)
		}
		p := ixgotest.Compile(b, src.String(), nil)
		b.Run(fmt.Sprintf("unused=%d", unused), func(b *testing.B) {
			b.Run("full", func(b *testing.B) {
				for b.Loop() {
					if _, err := x.MarshalBytecode(p); err != nil {
						b.Fatal(err)
					}
				}
			})
			for _, name := range []string{"Run", "Apply"} {
				data, err := x.MarshalEntryPoints(p, name)
				if err != nil {
					b.Fatal(err)
				}
				b.Run("marshal/"+name, func(b *testing.B) {
					for b.Loop() {
						if _, err := x.MarshalEntryPoints(p, name); err != nil {
							b.Fatal(err)
						}
					}
					b.ReportMetric(float64(len(data)), "image-B")
				})
				b.Run("load/"+name, func(b *testing.B) {
					for b.Loop() {
						if _, err := x.LoadBytecode(data); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
			b.Run("explain", func(b *testing.B) {
				for b.Loop() {
					if _, err := x.ExplainEntryPoints(p, "Apply"); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}
