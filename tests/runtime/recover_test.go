package runtime_test

import (
	"errors"
	"math"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestRecoverAcrossFrames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      any
	}{
		{"named", `func f()(n int){defer func(){n++}();defer func(){if recover()!=nil{n+=10}}();n=2;panic("x")}`, 13},
		{"zero", `func f()(int,string){defer func(){recover()}();panic("x")}`, []any{0, ""}},
		{"caller", `func g(){panic("x")};func h()(r int){defer func(){if recover()!=nil{r=7}}();g();return 1};func f()int{return 2*h()+1}`, 15},
		{"failedReturn", `func g()(int,int){panic("bad")};func f()(int,int){defer func(){recover()}();_,_=42,99;return g()}`, []any{0, 0}},
		{"deferredPanic", `func f()int{ defer func(){recover()}();defer panic(2);return 9 }`, 9},
		{"indirect", `func helper()bool{return recover()!=nil};func f()(n int){
			defer func(){if !helper() && recover()!=nil && recover()==nil {n=3}}();panic(nil)
		}`, 3},
		{"nested", `func inner()(n int){defer func(){if recover()!=nil{n=2}}();panic("inner")}
		func f()(v int){defer func(){v=inner();if recover()!=nil {v+=1}}();panic("outer")}`, 3},
		{"runtime", `func f()(ok bool){defer func(){ok=recover()!=nil}();var z int;return 1/z==3}`, true},
		{"mapIdentity", `func f()(n int){
			m:=map[int]int{1:2}
			defer func(){recover().(map[int]int)[1]+=7; n=m[1]}()
			panic(m)
		}`, 9},
		{"namedSlice", `type Batch []int
		func f()(n int){defer func(){n=recover().(Batch)[0]}(); panic(Batch{42})}`, 42},
		{"withoutPanic", `func f()bool{return recover()==nil}`, true},
		{"message", `import "fmt"
		func f()(s string){defer func(){s=fmt.Sprint(recover())}();panic(fmt.Errorf("number %d",4))}`, "number 4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := ixgotest.Func(t, ixgotest.Compile(t, tc.src, nil), "f")
			for _, budget := range []int{1, 2, 10000} {
				f.Budget = budget
				v, err := f.Call()
				for n := 0; err == x.ErrBudget && n < 300; n++ {
					v, err = f.Resume()
				}
				if err != nil || !reflect.DeepEqual(v.Interface(), tc.want) {
					t.Fatalf("budget %d: got %v, %v, want %v", budget, v.Interface(), err, tc.want)
				}
			}
		})
	}
}
func TestRecoverContainerIdentity(t *testing.T) {
	for name, body := range map[string]string{
		"int64 key": `func run()(ok bool) {
   m:=map[int64]int{1:40}
   defer func(){r:=recover().(map[int64]int);r[1]+=2;ok=m[1]==42}()
   panic(m)
  }`,
		"nil map": `func run()(ok bool) {
   var m map[any]bool
   defer func(){r,yes:=recover().(map[any]bool);ok=yes && r==nil}()
   panic(m)
  }`,
		"named key": `type ID int
  func run()(ok bool) {
   m:=map[ID]int{1:40}
   defer func(){r:=recover().(map[ID]int);r[1]+=2;ok=m[1]==42}()
   panic(m)
  }`,
		"slice": `type ID int
  func run()(ok bool) {
   s:=[]ID{40}
   defer func(){r:=recover().([]ID);r[0]+=2;ok=s[0]==42}()
   panic(s)
  }`,
		"array": `type ID int
  func run()(ok bool) {
   a:=[1]ID{42}
   defer func(){ok=recover().([1]ID)==a}()
   panic(a)
  }`,
	} {
		t.Run(name, func(t *testing.T) { ixgotest.CheckRoundTrip(t, ixgotest.Compile(t, body, nil), true) })
	}
}

func TestRecoverSuspensionAndCancellation(t *testing.T) {
	p := ixgotest.Compile(t, `func f()(r int){defer func(){ pause();if recover()!=nil{r++} }();panic("boom")}`, x.Bindings{"pause": x.Yield{}})
	f := ixgotest.Func(t, p, "f")
	for i := range 2 {
		if _, err := f.Call(); !errors.Is(err, x.ErrYield) {
			t.Fatal(err)
		}
		if i == 0 {
			if err := f.Cancel(); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if v, err := f.Resume(); err != nil || v.Int() != 1 {
			t.Fatal(v, err)
		}
	}
}

func TestDeferredBuiltinDoesNotRecover(t *testing.T) {
	p := ixgotest.Compile(t, `func f(){defer recover();panic("still panicking")}`, nil)
	if _, err := ixgotest.Func(t, p, "f").Call(); err == nil || !strings.Contains(err.Error(), "still panicking") {
		t.Fatal(err)
	}
}

func TestActivePanicValue(t *testing.T) {
	p := ixgotest.Compile(t, `func f(){defer child();panic("outer")}
func child(){panic("inner")}`, nil)
	f := ixgotest.Func(t, p, "f")
	for _, budget := range []int{1, 1000} {
		f.Budget = budget
		_, err := f.Call()
		for n := 0; n < 100 && err == x.ErrBudget; n++ {
			_, err = f.Resume()
		}
		var failure *x.PanicError
		if !errors.As(err, &failure) || failure.Value != "inner" || failure.Previous == nil || failure.Previous.Value != "outer" || failure.Function != "child" || failure.Position.Line == 0 {
			t.Fatalf("budget %d: %#v", budget, err)
		}
	}
}

func TestDeferredRecoverInDeferredFunction(t *testing.T) {
	p := ixgotest.Compile(t, `
 func helper(){defer recover()}
 func run()(n int) {
   defer func(){if recover()!=nil {n=-1}}()
   defer func(){
      defer func(){if recover()!=nil{n=-2}}()
      defer recover()
      defer helper()
      n=7
   }()
   panic(4)
 }
 func fail(){defer func(){defer recover();panic("inner")}();panic("outer")}
 `, nil)
	for _, budget := range []int{1, x.DefaultBudget} {
		i := ixgotest.New(t, p)
		f := ixgotest.Bind(t, i, "run")
		f.Budget = budget
		v, err := f.Call()
		for n := 0; n < 200 && err == x.ErrBudget; n++ {
			v, err = f.Resume()
		}
		if err != nil || v.Int() != 7 {
			t.Fatalf("budget=%d: %v %v", budget, v, err)
		}
		var fault *x.PanicError
		if _, err := ixgotest.Bind(t, i, "fail").Call(); !errors.As(err, &fault) || fault.Value != "inner" {
			t.Fatal(err)
		}
	}
}

func TestNilPanicBoundary(t *testing.T) {
	p := ixgotest.Compile(t, `
 func fail(v any){panic(v)}
 func nested(){defer panic("second");panic(nil)}
 func recovered()(v any){defer func(){v=recover()}();panic(nil)}
 func host(invoke func(func())){invoke(func(){panic(nil)})}
 func deferred(invoke func(func())){defer invoke(func(){panic(nil)})}
 func nestedHost(invoke func(func())){invoke(func(){host(invoke)})}
 `, nil)
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, prog)
		fail := ixgotest.Bind(t, i, "fail")
		for _, original := range []any{nil, new(runtime.PanicNilError), (*int)(nil)} {
			_, err := fail.Call(x.Any(original))
			var fault *x.PanicError
			if !errors.As(err, &fault) || fault.Value != original {
				t.Fatalf("panic(%#v) = %#v", original, err)
			}
		}
		_, err := ixgotest.Bind(t, i, "nested").Call()
		var fault *x.PanicError
		if !errors.As(err, &fault) || fault.Value != "second" || fault.Previous == nil || fault.Previous.Value != nil {
			t.Fatal(err)
		}
		if _, ok := ixgotest.Invoke(t, i, "recovered").Interface().(*runtime.PanicNilError); !ok {
			t.Fatal("recover lost nil panic")
		}
		relay, err := i.BindCallback(func(next func()) { next() })
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"host", "deferred", "nestedHost"} {
			_, err = ixgotest.Bind(t, i, name).Call(relay)
			if !errors.As(err, &fault) || fault.Value != nil {
				t.Fatalf("%s: %#v", name, err)
			}
		}
		replacement := new(runtime.PanicNilError)
		replace, err := i.BindCallback(func(next func()) {
			defer func() { recover(); panic(replacement) }()
			next()
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = ixgotest.Bind(t, i, "host").Call(replace)
		if !errors.As(err, &fault) || fault.Value != replacement {
			t.Fatalf("changed host panic: %#v", err)
		}
		var caught any
		host, err := i.BindCallback(func(next func()) {
			defer func() { caught = recover() }()
			next()
		})
		if err != nil {
			t.Fatal(err)
		}
		ixgotest.Invoke(t, i, "host", host)
		if _, ok := caught.(*runtime.PanicNilError); !ok {
			t.Fatalf("host recovered %#v", caught)
		}
	}
}

func TestRecoveredRuntimeError(t *testing.T) {
	p := ixgotest.Compile(t, `
	import ("errors"; "runtime"; "strings")
	type Fault interface { error; RuntimeError() }

	func bounds() (ok bool) {
		defer func() {
			v := recover()
			a, named := v.(runtime.Error)
			b, equivalent := v.(Fault)
			_, literal := v.(interface { Error() string; RuntimeError() })
			if named && equivalent && literal {
				a.RuntimeError()
				ok = a.Error() == b.Error() && strings.Contains(a.Error(), "index out of range")
			}
		}()
		var s []int
		_ = s[0]
		return
	}

	func run() bool {
		_, ordinary := errors.New("ordinary").(runtime.Error)
		return !ordinary && bounds()
	}
	`, nil)
	ixgotest.CheckRoundTrip(t, p, true)
}

func TestMakeSizePanic(t *testing.T) {
	p := ixgotest.Compile(t, `
	func ints(n, c int) { _ = make([]int, n, c) }
	func floats(n, c int) { _ = make([]float32, n, c) }
	func channel(n, c int) { _ = make(chan int, c) }
	func signals(n, c int) { _ = make(chan struct{}, c) }
	`, nil)
	const huge = math.MaxInt
	for _, prog := range []*x.Program{p, ixgotest.RoundTrip(t, p)} {
		i := ixgotest.New(t, prog)
		for _, tc := range []struct {
			fn           string
			n, c         int
			want         string
			runtimeError bool
		}{
			{"ints", huge, huge, "runtime error: makeslice: len out of range", true},
			{"ints", 0, huge, "runtime error: makeslice: cap out of range", true},
			{"floats", -1, huge, "runtime error: makeslice: len out of range", true},
			{"floats", 0, huge, "runtime error: makeslice: cap out of range", true},
			{"channel", 0, huge, "makechan: size out of range", true},
			{"ints", 0, 1 << 23, "slice capacity exceeds limit", false},
			{"channel", 0, 1 << 23, "channel capacity exceeds limit", false},
			{"signals", 0, huge, "channel capacity exceeds limit", false},
		} {
			_, err := ixgotest.Bind(t, i, tc.fn).Call(x.Int(tc.n), x.Int(tc.c))
			var fault *x.PanicError
			if !errors.As(err, &fault) {
				t.Fatalf("%s(%d,%d): %v", tc.fn, tc.n, tc.c, err)
			}
			_, typed := fault.Value.(runtime.Error)
			if typed != tc.runtimeError || fault.Message() != tc.want {
				t.Fatalf("%s(%d,%d): got %T %q, want %q (runtime.Error=%v)", tc.fn, tc.n, tc.c, fault.Value, fault.Message(), tc.want, tc.runtimeError)
			}
		}
	}
}
