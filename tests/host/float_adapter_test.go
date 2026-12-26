package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

const floatScript = `
 func scale(x float64) float64 { return blend(x, 2.5, -1) }
 func mixed(s string) float64 { return blend(3, 2.5, -float64(len(s))) }
 func run() float64 { return mixed("ab") }
`

func blend(a, b, c float64) float64 { return a*b + c }

func exportScale(t testing.TB, p *x.Program) func(float64) float64 {
	t.Helper()
	return ixgotest.GoFunc(t, ixgotest.Func(t, p, "scale")).(func(float64) float64)
}

func TestFloatAdapters(t *testing.T) {
	h := x.Bindings{"blend": blend}
	p := ixgotest.Compile(t, floatScript, h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		for _, plan := range q.ExplainPlan() {
			if plan.Name == "scale" && plan.Frame != "word" {
				t.Fatal(plan)
			}
		}
		scale := exportScale(t, q)
		if n := testing.AllocsPerRun(50, func() {
			if got := scale(3); got != 6.5 {
				t.Fatal(got)
			}
		}); n != 0 {
			t.Fatalf("float round trip allocated %g objects", n)
		}
		ixgotest.CheckScheduled(t, q, 5.5)
	}
}

func BenchmarkFloatAdapters(b *testing.B) {
	scale := exportScale(b, ixgotest.Compile(b, floatScript, x.Bindings{"blend": blend}))
	b.ReportAllocs()
	for b.Loop() {
		if scale(3) != 6.5 {
			b.Fatal("wrong result")
		}
	}
}
