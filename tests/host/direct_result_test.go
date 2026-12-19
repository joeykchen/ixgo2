package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestDirectRecordResult(t *testing.T) {
	p := ixgotest.Compile(t, `
        type label string
        type pair struct{ n int; text label }
        func makePair(n int)*pair
        func changed(p pair, v ...int) pair
        func run() int{
            if makePair(0)!=nil{panic("nil result")}
            a,b:=makePair(2),makePair(3)
            b.n=10
            if a==b || a.n!=2{panic("shared result")}
            fn:=changed
            p:=fn(*a)
            if p.text!="nil"{panic("nil tail")}
            nums:=[]int{10,30}
            q:=changed(p,nums...)
            if q.text!="sum"||nums[0]!=-1||p.n!=2{panic("spread")}
            return q.n
        }`, x.Bindings{
		"makePair": x.DirectFunc(func(c x.FunctionCall) x.Value {
			if c.Arg(0).Int() == 0 {
				return x.Value{}
			}
			return x.Record(c.Arg(0), x.String("base"))
		}),
		"changed": x.DirectFunc(func(c x.FunctionCall) x.Value {
			n, xs := c.Field(0, 0).Int(), c.Arg(1).Ints()
			if xs == nil {
				return x.Record(x.Int(n), x.String("nil"))
			}
			for _, v := range xs {
				n += v
			}
			xs[0] = -1
			return x.Record(x.Int(n), x.String("sum"))
		}),
	})
	runDirect(t, p, 42)
}

func TestDirectRecordShape(t *testing.T) {
	for _, bad := range []x.Value{x.Value{}, x.Record(), x.Record(x.Int(1), x.Int(2)), x.Record(x.Int(1), x.String("ok"), x.Bool(true))} {
		p := ixgotest.Compile(t, `type S struct {n int; s string}; func f() S;func run(){f()}`, x.Bindings{
			"f": x.DirectFunc(func(x.FunctionCall) x.Value { return bad }),
		})
		if _, err := ixgotest.Func(t, p, "run").Call(); err == nil {
			t.Fatal("accepted bad record result")
		}
	}
	for _, bad := range []string{"*int", "**S", "struct{ p *S }", "struct{ n S }", "struct{ m map[string]int }"} {
		if _, err := compiler.Compile("bad.go", "package main;type S struct{n int};func f() "+bad, x.Bindings{
			"f": x.DirectFunc(func(x.FunctionCall) x.Value { return x.Record() }),
		}); err == nil {
			t.Fatalf("accepted result %q", bad)
		}
	}
}
