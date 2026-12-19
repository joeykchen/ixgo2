//go:build !ixgo2_noreflect

package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestHostFunctionResult(t *testing.T) {
	b := x.Bindings{"makeFn": func(n int) func(int) int {
		if n < 0 {
			return nil
		}
		return func(a int) int { return n + a }
	}, "pair": func() (int, func(int, string) (int, string)) {
		return 2, func(n int, s string) (int, string) { return n + 40, s + "k" }
	}}
	ixgotest.CheckBoundString(t, `func run() string{
		a:=makeFn(40)
		b:=makeFn(41)
		if makeFn(-1)!=nil || a(2)!=42 || b(1)!=42{return "capture"}
		makePair:=pair
		n,f:=makePair()
		z,s:=f(n,"o")
		if z!=42 {return "tuple"}
		return s
	}`, b, "ok")
}

func TestNativeCallbackResult(t *testing.T) {
	p := ixgotest.Compile(t, `
		func makeFn(factory func(*int)func(int)int)func(int)int{
			n:=39
			if factory(nil)!=nil{return nil}
			return factory(&n)
		}
		func apply(f func(int)int)int{return f(2)}
	`, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, prog)
		factory, err := i.BindCallback(func(n *int) func(int) int {
			if n == nil {
				return nil
			}
			*n++
			return func(m int) int { return *n + m }
		})
		if err != nil {
			t.Fatal(err)
		}
		value := ixgotest.Invoke(t, i, "makeFn", factory)
		if got := ixgotest.Invoke(t, i, "apply", value).Int(); got != 42 {
			t.Fatal(got)
		}
	}
}
