package ixgo2_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/bench/workload"
	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// BenchmarkReload measures the entire lifecycle. Isolate the individual
// phases here for both a scalar loop and a package with library imports.
func BenchmarkStartup(b *testing.B) {
	const library = `package main
	import ("os";"sync")
	func lookup(n int) (any,bool) { var m sync.Map; m.Store(n, n); return m.Load(n) }
	func Frame(n int) float64 {
		if os.Getenv("x")!="" {panic("env")}
		v,_:=lookup(n)
		return float64(v.(int))
	}`
	for _, tc := range []struct {
		name, src string
		want      float64
	}{
		{"numeric", workload.Numeric, workload.WantNumeric(1)},
		{"library", library, 1},
	} {
		b.Run(tc.name, func(b *testing.B) {
			p, err := compiler.Compile("frame.go", tc.src, nil)
			if err != nil {
				b.Fatal(err)
			}
			data := ixgotest.Marshal(b, p)
			b.Run("Load", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := x.LoadBytecode(data); err != nil {
						b.Fatal(err)
					}
				}
			})
			p, err = x.LoadBytecode(data)
			if err != nil {
				b.Fatal(err)
			}
			b.Run("New", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := p.New(); err != nil {
						b.Fatal(err)
					}
				}
			})
			i := ixgotest.New(b, p)
			b.Run("Bind", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := i.Bind("Frame"); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("FirstCall", func(b *testing.B) {
				// Amortize timer stops. Each handle is called exactly once.
				var batch [128]*x.Func
				n := len(batch)
				b.ReportAllocs()
				for b.Loop() {
					if n == len(batch) {
						b.StopTimer()
						for j := range batch {
							batch[j] = ixgotest.Bind(b, i, "Frame")
						}
						n = 0
						b.StartTimer()
					}
					if v, err := batch[n].Call(x.Int(1)); err != nil || v.Float() != tc.want {
						b.Fatal(v, err)
					}
					n++
				}
			})
		})
	}
}
