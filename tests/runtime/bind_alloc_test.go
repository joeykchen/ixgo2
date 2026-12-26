//go:build !race

package runtime_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func bindInstance(t testing.TB) *x.Instance {
	return ixgotest.New(t, ixgotest.Compile(t, `
 func word(n int) int { return n+1 }
 func tagged(s string) int { return len(s)+1 }
 func child(s string) int { return tagged(s) }
 `, nil))
}

func TestBoundFirstCallAllocation(t *testing.T) {
	i := bindInstance(t)
	for _, tc := range []struct {
		name      string
		arg       x.Value
		maxAllocs float64
	}{
		{"word", x.Int(3), 0},
		{"tagged", x.String("abc"), 0},
		{"child", x.String("abc"), 1}, // first extension of the tagged register window
	} {
		// The warmup and measured invocation each start with a fresh stack.
		f, next := ixgotest.Bind(t, i, tc.name), ixgotest.Bind(t, i, tc.name)
		call := func() {
			if v, err := f.Call(tc.arg); err != nil || v.Int() != 4 {
				t.Fatalf("%s returned %v, %v", tc.name, v, err)
			}
			f = next
		}
		if got := testing.AllocsPerRun(1, call); got > tc.maxAllocs {
			t.Fatalf("%s allocated %g objects on the first call", tc.name, got)
		}
		if got := testing.AllocsPerRun(50, call); got != 0 {
			t.Fatalf("%s allocated %g objects per repeated call", tc.name, got)
		}
	}
}

func BenchmarkBind(b *testing.B) {
	i := bindInstance(b)
	for _, name := range []string{"word", "tagged", "child"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := i.Bind(name); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
