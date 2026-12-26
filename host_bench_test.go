//go:build !ixgo2_noreflect

package ixgo2_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Validate aliasing on every iteration, including after warmed-up reentry.
func BenchmarkHostBoundary(b *testing.B) {
	for _, tc := range []struct {
		name, src string
		host      any
	}{
		{"Direct", `func run()int{x:=40;return h(&x,&x)}`, func(a, b any) int { *a.(*int) += 2; return *b.(*int) }},
		{"Distinct", `func run()int{x,y:=40,2;return h(&x,&y)}`, func(a, b any) int { *a.(*int) += *b.(*int); return *a.(*int) }},
		{"Reflected", `func run()int{x:=40;return int(h(&x,&x))}`, func(a, b any) int64 { *a.(*int) += 2; return int64(*b.(*int)) }},
		{"Callback", `func run()int{x:=40;return h(&x,func()int{return x})}`, func(p *int, read func() int) int { *p += 2; return read() }},
	} {
		b.Run(tc.name, func(b *testing.B) {
			f := ixgotest.Func(b, ixgotest.Compile(b, tc.src, x.Bindings{"h": tc.host}), "run")
			b.ReportAllocs()
			for b.Loop() {
				if v, err := f.Call(); err != nil || v.Int() != 42 {
					b.Fatal(v, err)
				}
			}
		})
	}
}

// Three overlapping views must share a single backing array in both directions.
func BenchmarkBorrowedRows(b *testing.B) {
	const src = `func run() bool {
 rows := make([][]byte, 8)
 set(rows[4:], rows[:0], rows[1:7:7])
 return rows[0] == nil && rows[7][0] == 42
 }`
	set := func(tail, all, middle [][]byte) {
		all = all[:cap(all)]
		all[len(all)-1] = []byte{41}
		tail[len(tail)-1][0]++
	}
	f := ixgotest.Func(b, ixgotest.Compile(b, src, x.Bindings{"set": set}), "run")
	defer f.Release()
	b.ReportAllocs()
	for b.Loop() {
		if v, err := f.Call(); err != nil || !v.Bool() {
			b.Fatal(v, err)
		}
	}
}

type ContractReader interface{ Read() int }

// Distinct receiver identities with identical behavior exercise a single interface.
type LinkRecord[T any] struct{ N int }

func (r *LinkRecord[T]) Read() int { return r.N }

func BenchmarkContractLoad(b *testing.B) {
	types := []reflect.Type{
		reflect.TypeFor[LinkRecord[int]](), reflect.TypeFor[LinkRecord[uint]](),
		reflect.TypeFor[LinkRecord[string]](), reflect.TypeFor[LinkRecord[bool]](),
		reflect.TypeFor[LinkRecord[int8]](), reflect.TypeFor[LinkRecord[int16]](),
		reflect.TypeFor[LinkRecord[int32]](), reflect.TypeFor[LinkRecord[int64]](),
	}
	for _, n := range []int{1, 4, 8} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			h := x.Bindings{"example/host.ContractReader": reflect.TypeFor[ContractReader]()}
			var src strings.Builder
			src.WriteString("import \"example/host\";func run()int{sum:=0;")
			for i, t := range types[:n] {
				h[fmt.Sprintf("example/host.R%d", i)] = t
				fmt.Fprintf(&src, "sum+=(&host.R%d{N:1}).Read();", i)
			}
			src.WriteString("return sum}")
			p := ixgotest.Compile(b, src.String(), h)
			q := benchmarkLink(b, compiler.Options{}, p, h)
			if got := ixgotest.Run(b, q, "run").Int(); got != n {
				b.Fatal(got)
			}
		})
	}
}
