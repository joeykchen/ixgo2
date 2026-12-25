//go:build !ixgo2_noreflect

package ixgo2_test

import (
	"testing"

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
