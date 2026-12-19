package host_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestImageMethodSelectors(t *testing.T) {
	const source = `import s "test.example/sequence"
    type reader interface{Read()int}
    func read(v reader)int{return v.Read()}
    func run()int{
        n:=s.Number(3)
        saved:=n.Read
        return 10000*n.Read()+100*read(&n)+saved()
    }`
	const value = counterPkg + ".Number.Read"
	const pointer = counterPkg + ".(*Number).Read"
	add := func(offset int) x.DirectMethod {
		return func(c x.MethodCall) x.Value { return x.Int(c.Receiver().Int() + offset) }
	}
	p := ixgotest.Compile(t, source, x.Bindings{counterPkg: x.SourcePackage{"n.go": counterSource}, value: add(10), pointer: add(20)})
	wire := ixgotest.Marshal(t, p)
	opt := x.LoadOptions{}
	for _, bad := range []x.Bindings{
		nil, {value: add(10)}, {pointer: add(20)}, {value: add(10), pointer: x.DirectMethod(nil)}, {value: func() {}, pointer: add(20)},
	} {
		if q, err := opt.LoadBytecode(wire, bad); q != nil || err == nil {
			t.Fatal("accepted invalid bindings")
		}
	}
	load := func(wire []byte, k int) *x.Program {
		t.Helper()
		hosts := x.Bindings{value: add(k), pointer: add(k + 10)}
		q, err := opt.LoadBytecode(wire, hosts)
		if err != nil {
			t.Fatal(err)
		}
		clear(hosts)
		return q
	}
	a, b := load(wire, 30), load(wire, 50)
	clear(wire)
	runDirect(t, p, 132303)
	runDirect(t, a, 334303)
	runDirect(t, b, 536303)
	runDirect(t, load(ixgotest.Marshal(t, b), 70), 738303)
}

func TestImageMethodBodies(t *testing.T) {
	const source = `import s "test.example/sequence"
    type sender interface{Send(int)}
    func deferred(v sender){defer v.Send(2)}
    func run()int{
        b:=s.Buffer{Data:make(chan int,2)}
        var v sender=&b
        v.Send(3)
        deferred(v)
        go b.Send(1)
        return b.Total+100*(<-b.Data)+(<-b.Data)
    }`
	const key = counterPkg + ".(*Buffer).Send"
	original := x.DirectMethod(func(c x.MethodCall) x.Value { panic("old binding") })
	p := ixgotest.Compile(t, source, x.Bindings{counterPkg: x.SourcePackage{"n.go": counterSource}, key: original})
	send := x.DirectMethod(func(c x.MethodCall) x.Value {
		c.SetField(1, x.Int(c.Field(1).Int()+c.Arg(0).Int()))
		return x.Value{}
	})
	q := ixgotest.Rebind(t, p, x.Bindings{key: send})
	runDirect(t, q, 204)
}

func TestInvalidDirectMethodName(t *testing.T) {
	bad := x.DirectMethod(func(x.MethodCall) x.Value { return x.Value{} })
	_, err := compiler.Compile("main.go", "package main", x.Bindings{"Read": bad})
	if err == nil || err.Error() != `invalid method binding "Read"` {
		t.Fatalf("unexpected diagnostic %v", err)
	}
}
