package host_test

import (
	"go/ast"
	"reflect"
	"strings"
	"testing"

	xast "github.com/goplus/xgo/ast"
	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestCallbackBindingRoutes(t *testing.T) {
	apply := ixgo2.HostFunc[func(func() int) int](func(f ixgo2.CallFrame) {
		f.SetInt(0, f.Callback(0)()[0].Int()+1)
	})
	for _, decl := range []string{"", "func apply(func() int) int;", "func apply(func() int) int {return 0};"} {
		src := "package main;" + decl + "func run() int { return apply(func() int {return 41}) }"
		b := ixgo2.Bindings{"apply": apply}
		p, err := compiler.Compile("test.go", src, b)
		if err != nil {
			t.Fatal(decl, err)
		}
		image, err := ixgo2.MarshalBytecode(p)
		if err != nil {
			t.Fatal(err)
		}
		b["apply"] = func(cb func() int) int { return cb() + 2 }
		q, err := (ixgo2.LoadOptions{}).LoadBytecode(image, b)
		if err != nil {
			t.Fatal(err)
		}
		for prog, want := range map[*ixgo2.Program]int{p: 42, q: 43} {
			if got := ixgotest.Run(t, prog, "run").Int(); got != want {
				t.Fatalf("%s: got %d, want %d", decl, got, want)
			}
		}
		bad := apply
		bad.Effect = ixgo2.EffectPure
		b["apply"] = bad
		if _, err := compiler.Compile("test.go", src, b); err == nil || !strings.Contains(err.Error(), "apply: callbacks require EffectUnknown") {
			t.Fatalf("%s: %v", decl, err)
		}
		if _, err := (ixgo2.LoadOptions{}).LoadBytecode(image, b); err == nil {
			t.Fatal("accepted invalid effect")
		}
	}
}

func TestTypedCallbackSignature(t *testing.T) {
	check := ixgo2.HostFunc[func(func(), func() bool)](func(f ixgo2.CallFrame) {
		if catchPanic(func() { f.Condition(0) }) == nil || catchPanic(func() { f.Action(1) }) == nil {
			t.Fatal("accepted mismatched callback signature")
		}
	})
	p := ixgotest.Compile(t, "func run(){check(nil,nil)}", ixgo2.Bindings{"check": check})
	ixgotest.Run(t, p, "run")
}

func TestListenerSignatures(t *testing.T) {
	check := ixgo2.HostFunc[func(func(int), func(int) int, func(...int))](func(f ixgo2.CallFrame) {
		for _, bad := range []func(){
			func() { ixgo2.HostListener2(f, 0, ixgo2.Int, ixgo2.Int) },
			func() { ixgo2.HostListener(f, 1, ixgo2.Int) },
			func() { ixgo2.HostListener(f, 2, ixgo2.Int) },
			func() { ixgo2.HostListener(f, 0, ixgo2.String)("bad") },
		} {
			if catchPanic(bad) == nil {
				t.Fatal("accepted mismatched listener")
			}
		}
	})
	p := ixgotest.Compile(t, "func run(){check(func(int){},nil,nil)}", ixgo2.Bindings{"check": check})
	ixgotest.Run(t, p, "run")
}

func TestHostResultSurvivesReentry(t *testing.T) {
	b := ixgo2.Bindings{
		"pair": ixgo2.HostFunc[func(func() (int, int)) (int, int)](func(f ixgo2.CallFrame) {
			f.SetInt(0, 40)
			next := f.Callback(0)
			next()
			f.SetInt(1, next()[1].Int())
		}),
	}
	p := ixgotest.Compile(t, `func run() int {
		n := 0
		a,b := pair(func()(int,int){ n++; return -1,n })
		return a+b
	}`, b)
	q, err := (ixgo2.LoadOptions{}).LoadBytecode(ixgotest.Marshal(t, p), b)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*ixgo2.Program{p, q} {
		fn := ixgotest.Func(t, prog, "run")
		fn.Budget = 1
		v, err := fn.Call()
		for n := 0; n < 200 && err == ixgo2.ErrBudget; n++ {
			v, err = fn.Resume()
		}
		if err != nil || v.Int() != 42 {
			t.Errorf("got %v, %v", v, err)
		}
	}
}

const pointerCallback = `func run() int {
	return save(func(p, q *int, delta ...int) int {
		if p != q { panic("lost alias") }
		if p == nil { return 42 }
		if len(delta) == 0 { panic("missing delta") }
		*p += delta[0]
		return *q
	})
}`

func TestStaticPointerCallback(t *testing.T) {
	var saved ixgo2.HostCallback
	call := func() int {
		n := 40
		v := saved(ixgo2.Pointer(&n), ixgo2.Pointer(&n), ixgo2.Ints([]int{2}))
		if v[0].Int() != n {
			panic("lost write")
		}
		return n
	}
	b := ixgo2.Bindings{"save": ixgo2.HostFunc[func(func(*int, *int, ...int) int) int](func(f ixgo2.CallFrame) {
		saved = f.Callback(0)
		f.SetInt(0, call())
	})}
	p := ixgotest.Compile(t, pointerCallback, b)
	for _, prog := range []*ixgo2.Program{p, ixgotest.Rebind(t, p, b)} {
		if got := ixgotest.Run(t, prog, "run").Int(); got != 42 || call() != 42 {
			t.Fatal(got)
		}
		nilPtr := ixgo2.Pointer[int](nil)
		if got := saved(nilPtr, nilPtr, ixgo2.Ints(nil))[0].Int(); got != 42 {
			t.Fatal(got)
		}
		bad := ixgo2.Pointer[float64](nil)
		if got, _ := catchPanic(func() { saved(bad, bad, ixgo2.Ints(nil)) }).(string); !strings.Contains(got, "expected *int") {
			t.Fatal(got)
		}
	}
}

func TestStaticRecordCallback(t *testing.T) {
	var saved ixgo2.HostCallback
	call := func() int {
		out := saved(ixgo2.Record(ixgo2.Int(40)))
		if out[1].Func() == nil {
			panic("missing result closure")
		}
		return out[0].Interface().(HostRecord).N
	}
	b := ixgo2.Bindings{
		"example/host.Record": reflect.TypeFor[HostRecord](),
		"example/host.Save": ixgo2.HostFunc[func(func(HostRecord) (HostRecord, func() int)) int](func(f ixgo2.CallFrame) {
			saved = f.Callback(0)
			f.SetInt(0, call())
		}),
	}
	p := ixgotest.Compile(t, `import "example/host"
	func run() int {
		return host.Save(func(r host.Record) (host.Record,func()int) {
			r.N+=2
			return r,func()int{return r.N}
		})
	}
	`, b)
	for _, prog := range []*ixgo2.Program{p, ixgotest.Rebind(t, p, b)} {
		if got := ixgotest.Run(t, prog, "run").Int(); got != 42 || call() != 42 {
			t.Fatal(got)
		}
		next := saved(ixgo2.Record(ixgo2.Int(20)))[1].Func()
		if got := ixgotest.Call(t, next).Int(); got != 22 {
			t.Fatal(got)
		}
		if got := catchPanic(func() { saved(ixgo2.Record(ixgo2.Bool(true))) }); got == nil {
			t.Fatal("accepted mismatched field")
		}
	}
}

// Both arguments print as ast.ChanDir and use the same numeric slot.
func TestImageCallbackPackage(t *testing.T) {
	visit := func(n int) ixgo2.HostSpec {
		return ixgo2.HostFunc[func(func(ast.ChanDir) int) int](func(f ixgo2.CallFrame) {
			f.SetInt(0, f.Callback(0)(ixgo2.Int(n))[0].Int())
		})
	}
	b := ixgo2.Bindings{
		"example/host.ID":    reflect.TypeFor[ast.ChanDir](),
		"example/host.Visit": visit(1),
	}
	p := ixgotest.Compile(t, `import "example/host"
	func run() int { return host.Visit(func(n host.ID) int { return int(n) + 40 }) }`, b)
	b["example/host.Visit"] = visit(2)
	if got := ixgotest.Run(t, ixgotest.Rebind(t, p, b), "run").Int(); got != 42 {
		t.Fatalf("compatible replacement returned %d", got)
	}
	b["example/host.Visit"] = ixgo2.HostFunc[func(func(xast.ChanDir) int) int](func(ixgo2.CallFrame) {})
	if _, err := (ixgo2.LoadOptions{}).LoadBytecode(ixgotest.Marshal(t, p), b); err == nil {
		t.Fatal("accepted a callback parameter from a different package")
	}
}
