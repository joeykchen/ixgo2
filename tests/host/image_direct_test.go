package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImageDirectFunction(t *testing.T) {
	const src = `type pair struct{n int;label string}
    func makePair(n int)*pair
    func add(x pair,p *pair,v ...int)int
    func run()int{
        if makePair(0)!=nil{panic("typed nil")}
        p:=makePair(2)
        f:=add
        n:=f(*p,p)
        if f(*p,nil,3)!=3{panic("spread")}
        return n+p.n
    }`
	bindings := func(offset int) x.Bindings {
		return x.Bindings{
			"makePair": x.DirectFunc(func(c x.FunctionCall) x.Value {
				if c.Arg(0).Int() == 0 {
					return x.Value{}
				}
				return x.Record(x.Int(c.Arg(0).Int()+offset), x.String("ok"))
			}),
			"add": x.DirectFunc(func(c x.FunctionCall) x.Value {
				if c.Nil(1) {
					return x.Int(c.Arg(2).Ints()[0])
				}
				if c.Arg(2).Ints() != nil || c.Field(0, 1).Text() != "ok" {
					panic("record")
				}
				c.SetField(1, 0, x.Int(7))
				return c.Field(0, 0)
			}),
		}
	}
	p := ixgotest.Compile(t, src, bindings(0))
	wire := ixgotest.Marshal(t, p)
	opt := x.LoadOptions{}
	for _, bad := range []any{nil, x.DirectFunc(nil), func() {}} {
		h := bindings(2)
		h["add"] = bad
		if q, err := opt.LoadBytecode(wire, h); q != nil || err == nil {
			t.Fatal("accepted invalid direct binding")
		}
	}
	for _, n := range []int{3, 10} {
		h := bindings(n)
		q, err := opt.LoadBytecode(wire, h)
		if err != nil {
			t.Fatal(err)
		}
		clear(h)
		clear(wire)
		runDirect(t, q, n+9)
		wire = ixgotest.Marshal(t, q)
	}
}

func TestImageDirectLink(t *testing.T) {
	const source = `import ("lib";_ "unsafe")
    //go:linkname linked lib.Number
    func linked()int
    func run()int{return lib.Number()*10+linked()}`
	number := func(n int) x.DirectFunc { return func(x.FunctionCall) x.Value { return x.Int(n) } }
	p := ixgotest.Compile(t, source, x.Bindings{
		"lib":        x.SourcePackage{"lib.go": "package lib;func Number()int{return 3}"},
		"lib.Number": x.LinkBinding{Target: number(4)},
	})
	q, err := (x.LoadOptions{}).LoadBytecode(ixgotest.Marshal(t, p), x.Bindings{
		"lib.Number": x.LinkBinding{Default: number(6), Target: number(7)},
	})
	if err != nil {
		t.Fatal(err)
	}
	runDirect(t, p, 34)
	runDirect(t, q, 37)
}
