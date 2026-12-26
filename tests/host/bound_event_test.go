package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestBindEvent(t *testing.T) {
	var events [2]*x.Func
	b := x.Bindings{
		"pause": x.Yield{},
		"listen": x.HostFunc[func(func(int) int)](func(f x.CallFrame) {
			for j := range events {
				fn, err := f.BindCallback(0)
				if err != nil {
					panic(err)
				}
				events[j] = fn
			}
		}),
	}
	p := ixgotest.Compile(t, `
func Empty(){listen(nil)}
func Register(){ n:=0; listen(func(d int) int {n+=d;pause();return n}) }`, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		i := ixgotest.New(t, prog)
		ixgotest.Invoke(t, i, "Empty")
		if events != [2]*x.Func{} {
			t.Fatal("bound a nil callback")
		}
		ixgotest.Invoke(t, i, "Register")
		// Both suspended invocations share n but own independent stacks.
		yield := func(fn *x.Func, delta int) {
			t.Helper()
			if _, err := fn.Call(x.Int(delta)); err != x.ErrYield {
				t.Fatalf("expected yield, got %v", err)
			}
		}
		first, second := events[0], events[1]
		yield(first, 40)
		yield(second, 2)
		if v, err := first.Resume(); err != nil || v.Int() != 42 {
			t.Fatal(v, err)
		}
		if err := second.Cancel(); err != nil {
			t.Fatal(err)
		}
		if err := second.Release(); err != nil {
			t.Fatal(err)
		}
		if _, err := second.Call(x.Int(1)); err != x.ErrReleased {
			t.Fatal(err)
		}
		yield(first, 1)
		if v, err := first.Resume(); err != nil || v.Int() != 43 {
			t.Fatal(v, err)
		}
	}
}
