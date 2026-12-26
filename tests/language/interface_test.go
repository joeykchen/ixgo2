package language_test

import (
	"errors"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestInterfaceBoxing(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	type Alias = int
	type Holder struct { V any }
	var first,second any = pair()
	func pair()(int,string){return 3, "text"}
	func values()(any,any){return pair()}
	func check(x,y any)bool{return x==Alias(3) && y=="text"}
	func (h Holder) match(x any)bool{return h.V==x}
	func run()bool{
		x,y:=values()
		if !check(pair()) || !check(first,second) || !check(x,y) {return false}
		if 3 != first || 3 == second || any(3.0)==first {return false}
		h:=Holder{V:4}
		if !h.match(4) || h.match(first) {return false}
		h.V=second
		switch h.V {
		case "text":
			return true
		}
		return false
	}
	`, nil))
	fn := ixgotest.Bind(t, inst, "run")
	fn.Budget = 1
	v, err := fn.Call()
	for errors.Is(err, x.ErrBudget) {
		v, err = fn.Resume()
	}
	if err != nil || !v.Bool() {
		t.Fatalf("got %v, %v", v.Interface(), err)
	}
}

func TestInterfaceAssertions(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	func look(x any)(int,bool,any,bool) {
		n,ok:=x.(int)
		y,present:=x.(any)
		return n,ok,y,present
	}
	func assert(x any)string {return x.(string)}
	func aliases() bool {
		var nilSlice []string
		var v any=nilSlice
		s,ok:=v.([]string)
		if !ok || v==nil || s!=nil {return false}
		s=[]string{"a"}
		v=s
		v.([]string)[0]="b"
		if s[0]!="b" {return false}
		a:=[2]int{1,2}
		v=a
		a[0]=9
		b:=v.([2]int)
		b[1]=8
		z,ok:=v.([3]int)
		return !ok && z==[3]int{} && v==[2]int{1,2}
	}
	func compare()bool {return any([]string{})==any([]string{})}
	`, nil))
	look := ixgotest.Bind(t, inst, "look")
	for _, value := range []any{3, int64(3), float64(3), nil, []string(nil)} {
		n, ok := value.(int)
		want := []any{n, ok, value, value != nil}
		if got := ixgotest.Call(t, look, x.Any(value)).Interface(); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	}
	if !ixgotest.Invoke(t, inst, "aliases").Bool() {
		t.Fatal("incorrect array or slice boxing")
	}
	for _, value := range []any{3, nil} {
		if _, err := ixgotest.Bind(t, inst, "assert").Call(x.Any(value)); err == nil || !strings.Contains(err.Error(), "interface conversion") {
			t.Fatalf("got %v", err)
		}
	}
	if _, err := ixgotest.Bind(t, inst, "compare").Call(); err == nil || !strings.Contains(err.Error(), "uncomparable") {
		t.Fatalf("got %v", err)
	}
}

func TestInterfaceAssignment(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	func run() (any,any,any,any) {
		var a,b any
		m:=map[int]string{1:"one"}
		a,b=m[1]
		var key,value any
		for key,value = range "🌿" {}
		return a,b,key,value
	}
	`, nil))
	want := []any{"one", true, 0, '🌿'}
	if got := ixgotest.Invoke(t, inst, "run").Interface(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestErrorInterface(t *testing.T) {
	inst := ixgotest.New(t, ixgotest.Compile(t, `
	import "fmt"
	func message(x error) string {
		var v any = x
		if v==nil {return "nil"}
		e,ok:=v.(error)
		if !ok || e!=x {return "bad"}
		defer e.Error()
		return e.Error()
	}
	func run() string {return message(fmt.Errorf("broken %d",3))}
	func convert() (out any) {
		defer func(){out=recover().(int)}()
		panic(any(5))
	}
	`, nil))
	msg := ixgotest.Bind(t, inst, "message")
	if ixgotest.Call(t, msg, x.Error(nil)).Text() != "nil" || ixgotest.Call(t, msg, x.Error(errors.New("missing"))).Text() != "missing" || ixgotest.Invoke(t, inst, "run").Text() != "broken 3" {
		t.Fatal("error method dispatch failed")
	}
	if got := ixgotest.Invoke(t, inst, "convert").Interface(); got != 5 {
		t.Fatalf("recover returned %#v", got)
	}
}

func TestNamedSliceIdentity(t *testing.T) {
	p := ixgotest.Compile(t, `
        type List []int
        type Other []int
        type HasLen interface{Len() int}
        func (s List) Len() int{return len(s)}
        func run()bool{
            var s List
            var v any=s
            if v==nil || v.(List)!=nil{return false}
            s=List{1,2,3}
            v=s[1:]
            if _,ok:=v.([]int);ok{return false}
            if _,ok:=v.(Other);ok{return false}
            a,ok:=v.(HasLen)
            if !ok || a.Len()!=2{return false}
            v.(List)[0]=4
            return s[1]==4
        }
        func produce() any{return List{1,2}}
    `, nil)
	i := ixgotest.New(t, p)
	if !ixgotest.Invoke(t, i, "run").Bool() {
		t.Fatal("lost named slice identity")
	}
	if _, err := ixgotest.Bind(t, i, "produce").Call(); err == nil || !strings.Contains(err.Error(), "script-only") {
		t.Fatalf("exported named value: %v", err)
	}
}

func TestAssertionDiagnostics(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
	type T int
	func (T) A(){}
	type Required interface { Z(); A(); B() }
	type Input interface{}
	type Alias = T
	func aliasValue(){var v any=map[Alias]byte{}; _=v.(int)}
	func aliasTarget(){var v any=1; _=v.(func(a byte, b ...Alias) rune)}
	func aliasMethod(){var v any=42; _=v.(interface{ Value(x Alias) byte })}
 func identity(){var v Input;_=v.(Input)}
 func concrete(){var v Input;_=v.(int)}
 func fromNamed(){var v Input="x";_=v.(int)}
 func nilValue(){ var v any; _ = v.(int) }
	func nilInterface(){var v any; _=v.(interface{ M() })}
	func record(){var v any=1; _=v.(struct{A int})}
	func mismatch(){ var v any = "s"; _ = v.(int) }
	func missing(){ var v any = 42; _ = v.(interface{ Value() int }) }
	func partial(){ var v any = T(1); _ = v.(Required) }
	func signature(){ var v any = T(1); _ = v.(interface{ A() bool }) }
	func private(){ var v any = 42; _ = v.(interface{ hidden() }) }
	`, nil))
	for name, want := range map[string]string{
		"aliasValue":   "runtime error: interface conversion: interface {} is map[main.T]uint8, not int",
		"aliasTarget":  "runtime error: interface conversion: interface {} is int, not func(uint8, ...main.T) int32",
		"aliasMethod":  "runtime error: interface conversion: int is not interface{Value(main.T) uint8}: missing method Value",
		"identity":     "interface conversion: interface is nil, not main.Input",
		"concrete":     "interface conversion: main.Input is nil, not int",
		"fromNamed":    "runtime error: interface conversion: main.Input is string, not int",
		"nilValue":     "interface conversion: interface {} is nil, not int",
		"nilInterface": "interface conversion: interface {} is nil, not interface { M() }",
		"record":       "runtime error: interface conversion: interface {} is int, not struct { A int }",
		"mismatch":     "runtime error: interface conversion: interface {} is string, not int",
		"missing":      "runtime error: interface conversion: int is not interface{Value() int}: missing method Value",
		"partial":      "runtime error: interface conversion: main.T is not main.Required: missing method B",
		"signature":    "runtime error: interface conversion: main.T is not interface{A() bool}: missing method A",
		"private":      "runtime error: interface conversion: int is not interface{hidden()}: missing method hidden",
	} {
		_, err := ixgotest.Bind(t, i, name).Call()
		var fault *x.PanicError
		if !errors.As(err, &fault) {
			t.Fatalf("%s: %v", name, err)
		}
		if got, ok := fault.Value.(runtime.Error); !ok || got.Error() != want {
			t.Errorf("%s: got %T %v, want %s", name, fault.Value, fault.Value, want)
		}
	}
}

func TestAssertionRefinement(t *testing.T) {
	p := ixgotest.Compile(t, `
		func first()any {type T int;return T(7)}
		func recovered()(out any){type T int;defer func(){out=recover()}();_=first().(T);return}
		func comma()bool {type T int;_,ok:=first().(T);return ok}
	`, nil)
	const mismatch = "runtime error: interface conversion: interface {} is main.T, not main.T"
	const scoped = mismatch + " (types from different scopes)"
	for _, entry := range []string{"recovered", "comma"} {
		for replace := 0; replace <= 2; replace++ {
			i := ixgotest.New(t, p)
			var events []x.PanicInfo
			i.SetPanic(func(info *x.PanicInfo) {
				events = append(events, *info)
				if len(events) == replace {
					info.Value = "edited"
				}
			})
			v, err := ixgotest.Bind(t, i, entry).Call()
			if err != nil || len(events) != 2 || events[0].Message() != mismatch || events[1].Message() != scoped || events[0].DebugInfo != events[1].DebugInfo {
				t.Fatalf("%s %d: %v events=%v", entry, replace, err, events)
			}
			for _, e := range events {
				if e.Unhandled || e.CommaOK != (entry == "comma") {
					t.Fatal(e)
				}
			}
			if entry == "comma" {
				if v.Bool() {
					t.Fatal("comma-ok assertion succeeded")
				}
			} else if replace == 2 {
				if v.Interface() != "edited" {
					t.Fatal(v.Interface())
				}
			} else if got, ok := v.Interface().(runtime.Error); !ok || got.Error() != scoped {
				t.Fatal(v.Interface())
			}
		}
	}
}

func TestNamedInterfaceSliceIdentity(t *testing.T) {
	p := ixgotest.Compile(t, `
		type E interface{}
		type F interface{}
		type Alias = any
		func run() bool {
			for _, x := range []any{[]E(nil), []E{}, []E{1}} {
				if _,ok:=x.([]E);!ok{return false}
				if _,ok:=x.([]F);ok{return false}
				if _,ok:=x.([]any);ok{return false}
			}
			switch any([]any{}).(type) {
			case []E: return false
			case []Alias: return true
			}
			return false
		}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestTaglessSwitchInterface(t *testing.T) {
	p := ixgotest.Compile(t, `
	type Flag bool
	func match(v any) bool {
		switch {
		case v: return true
		}
		return false
	}
	func run() bool {
		if match(nil) || match(false) || match(Flag(true)) || match([]int{}) {
			return false
		}
		calls := 0
		next := func() any { calls++; return calls == 2 }
		switch {
		case next(), next(), next(): return calls == 2
		}
		return false
	}
	`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestNilValueMethodWrapper(t *testing.T) {
	const wrapped = "value method main.T.F called using nil *T pointer"
	const ordinary = "runtime error: invalid memory address or nil pointer dereference"
	for _, tc := range []struct{ call, want string }{
		{"i.F()", wrapped},
		{"defer i.F()", "deferred: " + wrapped},
		{"defer (*T).F(p)", "deferred: " + wrapped},
		{"f := i.F; defer f()", "deferred: " + wrapped},
		{"g.F()", "value method main.G[...].F called using nil *G[...] pointer"},
		{"defer p.F()", ordinary},
		{"var outer I = (*Outer)(nil); outer.F()", ordinary},
		{"var v I; v.F()", ordinary},
		{"var v I; _ = v.F", ordinary},
	} {
		t.Run(tc.call, func(t *testing.T) {
			p := ixgotest.Compile(t, `
				import "runtime"
				type T int
				func (T) F() {}
				type G[A any] struct{}
				func (G[A]) F() {}
				type I interface { F() }
				type Outer struct{ T }
				var p *T
				var i I = p
				var g I = (*G[int])(nil)
				func run() (msg string) {
					defer func(){ msg += recover().(runtime.Error).Error() }()
					`+tc.call+`
					msg = "deferred: "
					return
				}
			`, nil)
			ixgotest.CheckRoundTrip(t, p, tc.want)
		})
	}
}

func TestUncomparableRuntimeErrors(t *testing.T) {
	p := ixgotest.Compile(t, `import "runtime"
	type S []int
	func fails(f func()) (ok bool) {
		defer func(){_,ok = recover().(runtime.Error)}()
		f()
		return false
	}
	func run() bool {
		var x any = S{}
		var m map[any]int
		return fails(func(){ _ = x == x }) &&
			fails(func(){ _ = m[x] }) && fails(func(){ delete(m,x) }) &&
			fails(func(){ map[any]int{}[x] = 1 }) &&
			fails(func(){ var y any = []int{}; _ = y == y }) &&
			[2]any{1,x} != [2]any{2,x}
	}`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}
