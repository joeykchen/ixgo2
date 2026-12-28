package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImageFactory(t *testing.T) {
	const src = operators + `
    func run()int{
        old:=Get()
        if old!=Get()||old.Optional!=nil{panic("aliases")}
        fn:=old.Run
        old.Run=nil
        if Get().Run!=nil{panic("detached")}
        a,b:=old.Pair(3)
        old.Run=fn
        return fn(1)+a+b
    }`
	p := ixgotest.Compile(t, src, x.Bindings{"Get": x.BindTable(func() *Operators { panic("used original factory") })})
	wire := ixgotest.Marshal(t, p)
	opt := x.LoadOptions{}
	for _, bad := range []any{nil, (func() *Operators)(nil), x.BindTable[Operators](nil), func() {}, x.BindTable(func() *struct{} { return nil })} {
		if q, err := opt.LoadBytecode(wire, x.Bindings{"Get": bad}); q != nil || err == nil {
			t.Fatal("accepted invalid factory")
		}
	}
	for _, n := range []int{2, 7} {
		shared := &Operators{Run: func(x int) int { return x + n }, Pair: func(x int) (int, int) { return x, n }}
		calls := 0
		hosts := x.Bindings{"Get": x.BindTable(func() *Operators { calls++; return shared })}
		q, err := opt.LoadBytecode(wire, hosts)
		if err != nil || calls != 0 {
			t.Fatal(err, calls)
		}
		clear(hosts)
		clear(wire)
		runDirect(t, q, 4+2*n)
		wire = ixgotest.Marshal(t, q)
	}
}
