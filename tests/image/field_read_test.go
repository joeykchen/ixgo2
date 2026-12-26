package image_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

// A panic-only body has an unreachable implicit return whose result
// window can extend beyond the frame. Liveness must not index those slots.
func TestFieldReadBeforePanic(t *testing.T) {
	src := "type Point struct{ X int }; func Run(s int) (" + strings.Repeat("int,", 128) + ") { a:=[]Point{{1}};" +
		strings.Repeat("s+=a[0].X;", 48) + "panic(s) }"
	ixgotest.RoundTrip(t, ixgotest.Compile(t, src, nil))
}

// Vary the number of static projections in one function, not the number
// of times a single projection executes.
func BenchmarkLoadElementFields(b *testing.B) {
	for _, n := range []int{1, 2, 8, 64, 256, 1024} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			src := "type Point struct{ X int }; func Run(s int) int { a:=[]Point{{1}};" +
				strings.Repeat("s+=a[0].X;", n) + "return s }"
			data := ixgotest.Marshal(b, ixgotest.Compile(b, src, nil))
			load := func() *x.Program {
				p, err := x.LoadBytecode(data)
				if err != nil {
					b.Fatal(err)
				}
				return p
			}
			if got := ixgotest.Run(b, load(), "Run", x.Int(3)).Int(); got != n+3 {
				b.Fatal(got)
			}
			b.ReportAllocs()
			for b.Loop() {
				load()
			}
		})
	}
}
