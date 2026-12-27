package ixgo2_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func BenchmarkUnusedBindings(b *testing.B) {
	for _, n := range []int{0, 128, 1024} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			benchmarkUnused(b, n, func(x int) int { return x + 1 })
		})
	}
}

func BenchmarkUnusedAdapters(b *testing.B) {
	benchmarkUnused(b, 1024,
		func(n int) int { return n },
		x.HostFunc[func(int) int](func(f x.CallFrame) { f.SetInt(0, f.Int(0)) }),
		x.HostFunc[func(func())](func(x.CallFrame) {}),
	)
}

func benchmarkUnused(b *testing.B, n int, adapters ...any) {
	h := x.Bindings{}
	for i := range n {
		h[fmt.Sprintf("example/host.F%d", i)] = adapters[i%len(adapters)]
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := compiler.Compile("main.go", "package main; func run() int {return 42}", h); err != nil {
			b.Fatal(err)
		}
	}
}

// Check the last loaded image outside the timed loop.
func benchmarkLink(b *testing.B, opt compiler.Options, p *x.Program, h x.Bindings) *x.Program {
	b.Helper()
	data := ixgotest.Marshal(b, p)
	b.ReportAllocs()
	for b.Loop() {
		var err error
		p, err = opt.LoadBytecode(data, h)
		if err != nil {
			b.Fatal(err)
		}
	}
	return p
}

// Scale the global table independently of the number of named result sites.
func BenchmarkGlobalSites(b *testing.B) {
	opt := compiler.Options{ScalarType: func(path, name string, _ reflect.Type) reflect.Type {
		if path == "time" && name == "Weekday" {
			return reflect.TypeFor[time.Weekday]()
		}
		return nil
	}}
	for _, n := range []int{1, 64, 256, 1024, 4096} {
		for _, tc := range []struct {
			name  string
			named int
		}{{"plain", 0}, {"sparse", 1}, {"dense", n}} {
			b.Run(fmt.Sprintf("%s/%d", tc.name, n), func(b *testing.B) {
				var src strings.Builder
				src.WriteString("package time; type Weekday int\n")
				for i := range n {
					typ := "int"
					if i >= n-tc.named {
						typ = "Weekday"
					}
					fmt.Fprintf(&src, "var G%d %s\n", i, typ)
				}
				p, err := opt.CompileFiles(map[string]string{"a.go": src.String()}, nil)
				if err != nil {
					b.Fatal(err)
				}
				q := benchmarkLink(b, opt, p, nil)
				g, ok := ixgotest.New(b, q).Global(fmt.Sprintf("G%d", n-1))
				if _, named := g.Interface().(time.Weekday); !ok || named != (tc.named > 0) {
					b.Fatal("wrong global type")
				}
			})
		}
	}
}

// Many call sites can share one adapter. A high number of different
// symbols should still link without a second symbol table.
func BenchmarkHostCallSites(b *testing.B) {
	const sites = 256
	for _, count := range []int{1, 2, sites} {
		h := x.Bindings{}
		var src strings.Builder
		src.WriteString("func run() int { n:=0;")
		for j := range sites {
			k := j % count
			name := fmt.Sprintf("Step%d", k)
			h[name] = func(n int) int { return n + k + 1 }
			fmt.Fprintf(&src, "n=%s(n);", name)
		}
		src.WriteString("return n}")
		p := ixgotest.Compile(b, src.String(), h)
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			q := benchmarkLink(b, compiler.Options{}, p, h)
			if got := ixgotest.Run(b, q, "run").Int(); got != sites*(count+1)/2 {
				b.Fatal(got)
			}
		})
	}
}
