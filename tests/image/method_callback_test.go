package image_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImageMethodCallback(t *testing.T) {
	const src = `type Counter struct{ n int }
 type Outer struct{ Counter }
 func(c *Counter) Step(){ for range 4 { c.n++ } }
 type Wrong int
 func(Wrong) Step(int){}
 func Visit(any)
 var value Outer
 func Run()int {
    Visit(nil)
    Visit(Wrong(2))
    Visit(&value)
    return value.n
 }
 func Read()int{return value.n}`
	h := x.Bindings{"Visit": x.MethodCallback{Name: "Step", Invoke: func(func()) { t.Fatal("original host reused") }}}
	data := ixgotest.Marshal(t, ixgotest.Compile(t, src, h))
	var opt compiler.Options
	for _, bad := range []any{nil, func(func()) {}, x.MethodCallback{Name: "Step"}, x.MethodCallback{Name: "Other", Invoke: func(func()) {}}} {
		h["Visit"] = bad
		if q, err := opt.LoadBytecode(data, h); err == nil || q != nil {
			t.Fatalf("accepted %#v", bad)
		}
	}
	for _, budget := range []int{x.DefaultBudget, 1} {
		missing := 0
		var saved func()
		h["Visit"] = x.MethodCallback{Name: "Step", Invoke: func(run func()) {
			if run == nil {
				missing++
				return
			}
			saved = run
			run()
		}}
		q, err := opt.LoadBytecode(data, h)
		if err != nil {
			t.Fatal(err)
		}
		inst := ixgotest.New(t, q)
		f := ixgotest.Bind(t, inst, "Run")
		f.Budget = budget
		got, err := f.Call()
		for steps := 0; steps < 500 && err == x.ErrBudget; steps++ {
			got, err = f.Resume()
		}
		if err != nil || got.Int() != 4 || missing != 2 || saved == nil {
			t.Fatal(got, err, missing)
		}
		saved()
		if got := ixgotest.Invoke(t, inst, "Read").Int(); got != 8 {
			t.Fatal(got)
		}
		data = ixgotest.Marshal(t, q)
	}
}
