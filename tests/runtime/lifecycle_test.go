package runtime_test

import (
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestRunInitOnce(t *testing.T) {
	p := ixgotest.Compile(t, `
 var n = 10
 var visits int
 type record struct{value int}
 var a [2]int
 var s record
 func init(){visits++;n+=visits}
 func read()int{return n+visits+s.value+a[0]}
 func makeCounter()func()int{base:=5;return func()int{base++;return n+base}}
 `, nil)
	for _, p := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.Instantiate(t, p)

		read := ixgotest.Bind(t, i, "read")
		if v := ixgotest.Call(t, read); v.Int() != 0 {
			t.Fatal(v)
		}
		counter := ixgotest.GoFunc(t, ixgotest.Invoke(t, i, "makeCounter").Func()).(func() int)
		for j := range 3 {
			if err := i.RunInit(); err != nil {
				t.Fatal(err)
			}
			if v := counter(); v != 17+2*j || ixgotest.Call(t, read).Int() != 12+j {
				t.Fatal(j, v)
			}
			if err := i.SetGlobal("n", x.Int(12+j)); err != nil {
				t.Fatal(err)
			}
			i.Abort()
			if counter() != 0 || ixgotest.Call(t, read).Interface() != nil {
				t.Fatal("aborted invocation")
			}
		}
		eager := ixgotest.New(t, p)
		if err := eager.SetGlobal("n", x.Int(44)); err != nil {
			t.Fatal(err)
		}
		if err := eager.RunInit(); err != nil || ixgotest.Invoke(t, eager, "read").Int() != 45 {
			t.Fatal("repeated init", err)
		}
	}
}

func TestRunInitAfterAbort(t *testing.T) {
	p := ixgotest.Compile(t, `var n int;func work()int{n++;pause();n++;return n}`, x.Bindings{"pause": x.Yield{}})
	i := ixgotest.New(t, p)
	f := ixgotest.Bind(t, i, "work")
	if _, err := f.Call(); err != x.ErrYield {
		t.Fatal(err)
	}
	i.Abort()
	if err := i.RunInit(); err != nil {
		t.Fatal(err)
	}
	if v, err := f.Resume(); err != nil || v.Interface() != nil || len(f.Stack()) != 0 {
		t.Fatal(v, err)
	}
	if _, err := f.Call(); err != x.ErrYield {
		t.Fatal(err)
	}
	if err := i.RunInit(); err != nil {
		t.Fatal(err)
	}
	if v, err := f.Resume(); err != nil || v.Int() != 3 {
		t.Fatal(v, err)
	}
}

func TestRunInitFailure(t *testing.T) {
	p := ixgotest.Compile(t, `var count int;func init(){count++;panic("bad")};func init(){count++}`, nil)
	i := ixgotest.Instantiate(t, p)
	var fault *x.PanicError
	if err := i.RunInit(); !errors.As(err, &fault) || fault.Value != "bad" {
		t.Fatal(err)
	}
	if err := i.RunInit(); err != nil {
		t.Fatal(err)
	}
	if v, _ := i.Global("count"); v.Int() != 1 {
		t.Fatal(v)
	}
}

func TestInstanceBudget(t *testing.T) {
	p := ixgotest.Compile(t, `var N int;func init(){N++};func main(){ N++;N++ }`, nil)
	for _, program := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		if i, err := program.NewWithConfig(x.InstanceConfig{Budget: 1}); i != nil || !errors.Is(err, x.ErrBudget) {
			t.Fatal(i, err)
		}
		i, err := program.Instantiate(x.InstanceConfig{Budget: 1, InitBudget: 100})
		if err != nil {
			t.Fatal(err)
		}
		fn := ixgotest.Bind(t, i, "main")
		if err := i.RunInit(); err != nil {
			t.Fatal(err)
		}
		if _, err := i.RunMain(); !errors.Is(err, x.ErrBudget) {
			t.Fatal(err)
		}
		if _, err := fn.Call(); err != x.ErrBudget {
			t.Fatal(err)
		}
		fn.Budget = 100
		if _, err := fn.Resume(); err != nil {
			t.Fatal(err)
		}
	}
}
