package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestDirectFunctionRecords(t *testing.T) {
	p := ixgotest.Compile(t, `type score int
 type point struct { x score; label string }
 type obj struct { p point }
 func add(n score, v point, dst *point) score
 func run()int{
  x:=obj{point{2,"ok"}}
  fn:=add
  if fn(3,x.p,&x.p)!=7 || x.p.x!=5 || add(4,x.p,nil)!=-1{panic("call")}
  defer fn(1,x.p,&x.p)
  return int(x.p.x)
 }`, x.Bindings{"add": x.DirectFunc(func(c x.FunctionCall) x.Value {
		if c.Nil(2) {
			return x.Int(-1)
		}
		n := c.Arg(0).Int() + c.Field(1, 0).Int()
		c.SetField(2, 0, x.Int(n))
		if c.Field(1, 1).Text() != "ok" {
			panic("record field")
		}
		return x.Int(c.Field(1, 0).Int() + c.Field(2, 0).Int())
	})})
	runDirect(t, p, 5)
}

func TestDirectFunctionBoundary(t *testing.T) {
	host := x.DirectFunc(func(c x.FunctionCall) x.Value { return x.Int(1) })
	for _, decl := range []string{"func f(x *int)", "func f(x ...*int)", "func f(x struct{ y map[string]int })", "func f() (int,int)", "func f() *int", "import \"time\"; func f(t time.Time)"} {
		if _, err := compiler.Compile("p.go", "package p\n"+decl, x.Bindings{"f": host}); err == nil {
			t.Errorf("accepted %s", decl)
		}
	}
	for _, fn := range []x.DirectFunc{host, func(c x.FunctionCall) x.Value { c.SetField(0, 0, x.Int(1)); return x.Value{} }, func(c x.FunctionCall) x.Value { c.Arg(0); return x.Value{} }} {
		p := ixgotest.Compile(t, `func f(x struct{a int});func run(){f(struct{a int}{})}`, x.Bindings{"f": fn})
		if _, err := ixgotest.Func(t, p, "run").Call(); err == nil {
			t.Fatal("expected boundary error")
		}
	}
}
