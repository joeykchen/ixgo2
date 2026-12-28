package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func BenchmarkHostPointerCall(b *testing.B) {
	p := ixgotest.Compile(b, `func run(p *int) int { if p == nil {return 0}; return *p }`, nil)
	n := 7
	for _, tc := range []struct {
		name string
		arg  x.Value
		want int
	}{
		{"value", x.Pointer(&n), n}, {"nil", x.Pointer[int](nil), 0},
	} {
		b.Run(tc.name, func(b *testing.B) {
			f := ixgotest.Func(b, p, "run")
			for b.Loop() {
				if v, err := f.Call(tc.arg); err != nil || v.Int() != tc.want {
					b.Fatal(v, err)
				}
			}
		})
	}
}
