package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestBindEvent(t *testing.T) {
	var first, second *x.Func
	var one, two error
	b := x.Bindings{
		"pause": x.Yield{},
		"listen": x.HostFunc[func(func(int) int)](func(f x.CallFrame) {
			first, one = f.BindCallback(0)
			second, two = f.BindCallback(0)
		}),
	}
	p := ixgotest.Compile(t, `
 func Empty(){listen(nil)}
 func Register(){ n:=0; listen(func(d int) int {n+=d;pause();return n}) }
 `, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		i := ixgotest.New(t, prog)
		ixgotest.Invoke(t, i, "Empty")
		if first != nil || second != nil || one != nil || two != nil {
			t.Fatal("nil callback", first, second, one, two)
		}
		ixgotest.Invoke(t, i, "Register")
		if one != nil || two != nil || first == nil || second == nil {
			t.Fatal("bind", one, two)
		}
		if _, err := first.Call(x.Int(40)); err != x.ErrYield {
			t.Fatal(err)
		}
		if _, err := second.Call(x.Int(2)); err != x.ErrYield {
			t.Fatal(err)
		}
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
		if _, err := first.Call(x.Int(1)); err != x.ErrYield {
			t.Fatal(err)
		}
		if v, err := first.Resume(); err != nil || v.Int() != 43 {
			t.Fatal(v, err)
		}
		if err := first.Release(); err != nil {
			t.Fatal(err)
		}
	}
}
