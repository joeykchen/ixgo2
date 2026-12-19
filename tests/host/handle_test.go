package host_test

import (
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestProxyHandleIdentity(t *testing.T) {
	type counter struct{ n int }
	var created []*counter
	h := x.Bindings{
		"proxy": x.SourcePackage{"base.go": `package proxy
 type Base struct{state any ` + "`ixgo2:\"handle\"`" + `; Label string}
 func (*Base) Reset(n int)
 func (Base) Next(step int) int`},
		"proxy.(*Base).Reset": x.DirectMethod(func(c x.MethodCall) x.Value {
			value := &counter{c.Arg(0).Int()}
			created = append(created, value)
			c.SetHandle(value)
			c.SetField(1, x.String("active"))
			return x.Value{}
		}),
		"proxy.Base.Next": x.DirectMethod(func(c x.MethodCall) x.Value {
			if c.Handle() == nil {
				return x.Int(-1)
			}
			native := c.Handle().(*counter)
			native.n += c.Arg(0).Int()
			return x.Int(native.n)
		}),
	}
	const input = `import "proxy"
 type Child struct{proxy.Base}
 type Runner interface{Next(int)int}
 func run()int{
   c:=Child{}
   if c.Next(0)!=-1{return 0}
   c.Reset(20)
   other:=c
   var r Runner=other
   if r.Next(1)!=21 || c.Next(1)!=22 || other.Label!="active"{return 1}
   c.Reset(19)
   return c.Next(1)+other.Next(0)
 }`
	p := ixgotest.Compile(t, input, h)
	raw := ixgotest.Marshal(t, p)
	q, err := (x.LoadOptions{}).LoadBytecode(raw, h)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, q} {
		if v := ixgotest.Run(t, prog, "run"); v.Int() != 42 {
			t.Fatal(v.Int())
		}
	}
	if len(created) != 4 || created[0] == created[2] || created[0].n != 22 || created[3].n != 20 {
		t.Fatal(created)
	}
	if _, err := compiler.Compile("x.go", "package main;import `proxy`;func x(v proxy.Base) any{return v.state}", h); err == nil || !strings.Contains(err.Error(), "unexported") {
		t.Fatalf("private field: %v", err)
	}
}

func TestProxyHandleDeclaration(t *testing.T) {
	const tag = " `ixgo2:\"handle\"`"
	for _, field := range []string{"private any", "private int" + tag, "Public any" + tag, "_ any" + tag, "X int; y any" + tag} {
		h := x.Bindings{"proxy": x.SourcePackage{"x.go": "package proxy;type T struct{" + field + "};func(T) Run()"},
			"proxy.T.Run": x.DirectMethod(func(c x.MethodCall) x.Value { return x.Value{} })}
		if _, err := compiler.Compile("x.go", "package main;import `proxy`;func f(){proxy.T{}.Run()}", h); err == nil {
			t.Fatal(field)
		}
	}
}
