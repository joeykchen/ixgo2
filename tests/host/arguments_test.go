package host_test

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func checkHostResult(t *testing.T, src string, bindings x.Bindings, want int) {
	t.Helper()
	p := ixgotest.Compile(t, src, bindings)
	q := ixgotest.Rebind(t, p, bindings)
	for _, prog := range []*x.Program{p, q} {
		if got := ixgotest.Run(t, prog, "run").Int(); got != want {
			t.Fatalf("got %d, want %d", got, want)
		}
	}
}

func TestDirectArgumentAliases(t *testing.T) {
	checkHostResult(t, `func run()int{
		v:=struct{ X int }{39}
		if !same(&v.X,&v.X) || change(&v.X,&v)!=42{return -1}
		return v.X
	}`, x.Bindings{
		"same": func(a, b any) bool {
			p := a.(*int)
			*p++
			return p == b
		},
		"change": func(a, b any) int {
			field := reflect.ValueOf(b).Elem().Field(0)
			field.SetInt(field.Int() + 1)
			*a.(*int)++
			return int(field.Int())
		},
	}, 42)
}
