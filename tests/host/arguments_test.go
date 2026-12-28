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

func TestPrivateScalarBorrows(t *testing.T) {
	h := x.Bindings{"add": func(a, b any) int {
		p, q := a.(*int), b.(*int)
		if p == q {
			*p += 2
		} else {
			*p += *q
		}
		return *p
	}}
	for _, body := range []string{
		"v:=40;return add(&v,&v)",
		"v,n:=40,2;add(&v,&n);return v",
		"v:=38;for i:=0;i<2;i++{add(&v,&v)};return v",
	} {
		p := ixgotest.Compile(t, "func run() int {"+body+"}", h)
		for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
			ixgotest.CheckScheduled(t, q, 42)
			f := ixgotest.Func(t, q, "run")
			if n := testing.AllocsPerRun(50, func() {
				if got, err := f.Call(); err != nil || got.Int() != 42 {
					t.Fatal(got, err)
				}
			}); n != 0 {
				t.Errorf("%s allocated %g objects", body, n)
			}
		}
	}
}

func TestBorrowedScalarsWriteThrough(t *testing.T) {
	h := x.Bindings{
		"set":  func(a, b any) bool { *a.(*bool) = true; *b.(*string) = "ready"; return true },
		"next": func(a, b any) float64 { *a.(*float64) += 0.5; return *b.(*float64) },
	}
	const src = `func run() bool {
    b,s:=false,""
    x:=41.5
    return set(&b,&s) && b && s=="ready" && next(&x,&x)==42 && x==42
 }`
	p := ixgotest.Compile(t, src, h)
	ixgotest.CheckRun(t, p)
	ixgotest.CheckRun(t, ixgotest.Rebind(t, p, h))
}

func TestPrivateBorrowTypedCells(t *testing.T) {
	h := x.Bindings{
		"check": func(a, b any) bool {
			if a != b {
				return false
			}
			switch p := a.(type) {
			case *bool:
				*p = !*p
				return *p
			case *string:
				if *p != "" {
					return false
				}
				*p = "set"
			case *float64:
				*p += 0.5
				return *p == 42
			default:
				return false
			}
			return true
		},
	}
	for _, body := range []string{
		`var v string; return check(&v, &v) && v == "set"`,
		`var v bool; return check(&v, &v) && v`,
		`v:=41.5; return check(&v, &v) && v==42`,
	} {
		p := ixgotest.Compile(t, "func run() bool {"+body+"}", h)
		for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
			ixgotest.CheckRun(t, q)
			f := ixgotest.Func(t, q, "run")
			if n := testing.AllocsPerRun(50, func() {
				if v, err := f.Call(); err != nil || !v.Bool() {
					t.Fatal(body, v, err)
				}
			}); n != 0 {
				t.Errorf("%s allocated %g objects", body, n)
			}
		}
	}
}

func TestPrivateBorrowRebind(t *testing.T) {
	const src = `func run() bool { v:=1; return inspect(&v,&v) }`
	p := ixgotest.Compile(t, src, x.Bindings{"inspect": func(a, b any) bool { return a == b }})
	ixgotest.CheckRun(t, p)
	// The same bytecode can be rebound to an adapter which keeps script identity.
	opaque := func(a, b any) bool { _, native := a.(*int); return a != nil && b != nil && !native }
	for _, binding := range []any{x.HostPredicate(opaque), framePredicate(opaque)} {
		ixgotest.CheckRun(t, ixgotest.Rebind(t, p, x.Bindings{"inspect": binding}))
	}
}

func TestBorrowWithEscapingPointer(t *testing.T) {
	const src = `
 var saved *int
 func update(v int) {
   add(&v,&v)
   if saved==nil { saved=&v }
 }
 func run() int {
   update(40)
   update(1)
   return *saved
 }`
	checkHostResult(t, src, x.Bindings{"add": func(a, b any) int { *a.(*int) += 2; return *b.(*int) }}, 42)
}

func TestBorrowAfterPanic(t *testing.T) {
	h := x.Bindings{"add": func(a, b any) int {
		p := a.(*int)
		*p += 2
		if *p != 42 {
			panic("interrupted")
		}
		return *b.(*int)
	}}
	p := ixgotest.Compile(t, "func run(v int) int { return add(&v,&v) }", h)
	for _, q := range []*x.Program{p, ixgotest.Rebind(t, p, h)} {
		f := ixgotest.Func(t, q, "run")
		if _, err := f.Call(x.Int(0)); err == nil {
			t.Fatal("missing host panic")
		}
		if got := ixgotest.Call(t, f, x.Int(40)); got.Int() != 42 {
			t.Fatal(got)
		}
	}
}
