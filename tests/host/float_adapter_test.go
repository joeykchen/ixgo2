package host_test

import (
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
	"testing"
)

func floatAdapters(t testing.TB) (*x.Program, x.Bindings) {
	t.Helper()
	hosts := x.Bindings{"blend": func(a, b, c float64) float64 { return a*b + c }}
	p := ixgotest.Compile(t, `
 func scale(x float64)float64{return blend(x,2.5,-1)}
 func mixed(x float64,s string)float64{return blend(x,2.5,-float64(len(s)))}
 `, hosts)
	return p, hosts
}

func TestFloatAdapters(t *testing.T) {
	p, h := floatAdapters(t)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		i := ixgotest.New(t, q)
		f := ixgotest.Bind(t, i, "scale")
		for _, plan := range q.ExplainPlan() {
			if plan.Name == "scale" && plan.Frame != "word" {
				t.Fatal(plan)
			}
		}
		if v := ixgotest.Call(t, f, x.Float(3)); v.Float() != 6.5 {
			t.Fatal(v)
		}
		exported := ixgotest.GoFunc(t, f).(func(float64) float64)
		if v := exported(3); v != 6.5 {
			t.Fatal(v)
		}
		if n := testing.AllocsPerRun(100, func() {
			if exported(3) != 6.5 {
				t.Fatal("wrong result")
			}
		}); n != 0 {
			t.Fatal(n)
		}
		mixed := ixgotest.Bind(t, i, "mixed")
		mixed.Budget = 1
		v, err := mixed.Call(x.Float(3), x.String("ab"))
		for err == x.ErrBudget {
			v, err = mixed.Resume()
		}
		if err != nil || v.Float() != 5.5 {
			t.Fatal(v, err)
		}
	}
}

func BenchmarkFloatAdapters(b *testing.B) {
	p, _ := floatAdapters(b)
	f := ixgotest.Func(b, p, "scale")
	scale := ixgotest.GoFunc(b, f).(func(float64) float64)
	b.ReportAllocs()
	for b.Loop() {
		if scale(3) != 6.5 {
			b.Fatal("wrong result")
		}
	}
}
