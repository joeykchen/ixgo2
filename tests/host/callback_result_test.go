package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestHostCallbackResult(t *testing.T) {
	var kept func() int
	hosts := x.Bindings{
		"count": func(next func() int) int {
			if next == nil {
				return -1
			}
			kept = next
			return next()*10 + next()
		},
		"negate": func(test func() bool) bool { return test == nil || !test() },
	}
	p := ixgotest.Compile(t, `
 func count(func()int)int
 func negate(func()bool)bool
 func run()int{
  if count(nil)!=-1 || !negate(nil){return -1}
  n:=0
  if !negate(func()bool{return n>0}){return -2}
  return count(func()int{n++;return n})
 }
 func fail()(v int){defer func(){if recover()=="bad"{v=42}}();return count(func()int{panic("bad")})}
 `, hosts)
	data := ixgotest.Marshal(t, p)
	q, err := (x.LoadOptions{}).LoadBytecode(data, hosts)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, q} {
		i := ixgotest.New(t, prog)
		fn := ixgotest.Bind(t, i, "run")
		fn.Budget = 1
		v, e := fn.Call()
		steps := 1
		for e == x.ErrBudget && steps < 500 {
			steps++
			v, e = fn.Resume()
		}
		if e != nil || v.Int() != 12 || steps < 10 || kept() != 3 || kept() != 4 {
			t.Fatalf("result %v, %v after %d steps", v, e, steps)
		}
		if n := ixgotest.Invoke(t, i, "fail").Int(); n != 42 {
			t.Fatal(n)
		}
	}
}
