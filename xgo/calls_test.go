package xgo_test

import (
	"bytes"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestEscapedLoopPredicates(t *testing.T) {
	const src = `package main
		func Pair() (func() bool,func() bool) {
			var a,b func() bool
			for i:=0; i<2; i++ {
				x:=i
				test:=func() bool { x++; return x==1 && i==0 }
				if i==0 { a=test } else { b=test }
			}
			return a,b
		}
		func run() {
			for i:=0; i<2; i=next(i,func() bool { return i==1 }) {}
		}
	`
	var saved []ixgo2.HostCallback
	b := ixgo2.Bindings{"next": ixgo2.HostFunc[func(int, func() bool) int](func(f ixgo2.CallFrame) {
		saved = append(saved, f.Callback(1))
		f.SetInt(0, f.Int(0)+1)
	})}
	checkScript(t, b, src, func(t *testing.T, i *ixgo2.Instance) {
		pair := stepCall(t, ixgotest.Bind(t, i, "Pair")).Results()
		if len(pair) != 2 {
			t.Fatalf("Pair() returned %d values", len(pair))
		}
		a, b := pair[0].Func(), pair[1].Func()
		if !stepCall(t, a).Bool() || stepCall(t, b).Bool() || stepCall(t, a).Bool() {
			t.Error("wrong loop body capture")
		}
		saved = nil
		stepCall(t, ixgotest.Bind(t, i, "run"))
		if len(saved) != 2 || !saved[0]()[0].Bool() || saved[1]()[0].Bool() {
			t.Error("wrong post statement capture")
		}
	})
}

func TestRecursivePredicateNativeReentry(t *testing.T) {
	const src = `
	func Run() bool {
		n := 0
		var test func() bool
		test = func() bool {
			n++
			saved := n
			if n < 3 && !again(n, test) { return false }
			n--
			return saved == n+1
		}
		return test() && n == 0
	}`
	var calls []int
	b := ixgo2.Bindings{"again": ixgo2.HostFunc[func(int, func() bool) bool](func(f ixgo2.CallFrame) {
		calls = append(calls, f.Int(0))
		f.SetBool(0, f.Callback(1)()[0].Bool())
	})}
	checkScript(t, b, src, func(t *testing.T, i *ixgo2.Instance) {
		calls = nil
		if !stepCall(t, ixgotest.Bind(t, i, "Run")).Bool() || !slices.Equal(calls, []int{1, 2}) {
			t.Fatalf("recursive callback calls: %v", calls)
		}
	})
}

func TestRecursivePredicateCancellation(t *testing.T) {
	const src = `
	func Run() bool {
		n := 0
		atTwo := func() bool { return n == 2 }
		var test func() bool
		test = func() bool {
			n++
			if n == 2 { observe(atTwo) }
			if n < 3 { test() }
			n--
			return true
		}
		return test()
	}`
	var saved ixgo2.HostCallback
	b := ixgo2.Bindings{"observe": ixgo2.HostFunc[func(func() bool)](func(f ixgo2.CallFrame) {
		saved = f.Callback(0)
	})}
	checkScript(t, b, src, func(t *testing.T, i *ixgo2.Instance) {
		saved = nil
		f := ixgotest.Bind(t, i, "Run")
		f.Budget = 1
		_, err := f.Call()
		for n := 0; err == ixgo2.ErrBudget && saved == nil && n < 200; n++ {
			_, err = f.Resume()
		}
		if err != ixgo2.ErrBudget || saved == nil {
			t.Fatalf("did not pause inside recursive call: %v", err)
		}
		if err := f.Cancel(); err != nil {
			t.Fatal(err)
		}
		if _, err := f.Resume(); err == nil || !saved()[0].Bool() {
			t.Error("cancelled frame resumed or lost captured state")
		}
	})
}

func TestResumeMultipleResults(t *testing.T) {
	const src = `
	func pair(n int) (int,int) {
		hit(n)
		if n==0 {return 0,1}
		x,y:=pair(n-1)
		return y,x+y
	}
	func run()(int,int){return pair(6)}
	func empty(v int){}
	func Check() int { empty(next()); return join(pair(6)) }`
	var order []int
	b := ixgo2.Bindings{
		"hit":  func(n int) { order = append(order, n) },
		"next": func() int { order = append(order, 7); return 0 },
		"join": func(x, y int) int { order = append(order, -1); return x*100 + y },
	}
	checkScript(t, b, src, func(t *testing.T, i *ixgo2.Instance) {
		order = nil
		v := stepCall(t, ixgotest.Bind(t, i, "run")).Results()
		if len(v) != 2 || v[0].Int() != 8 || v[1].Int() != 13 || !slices.Equal(order, []int{6, 5, 4, 3, 2, 1, 0}) {
			t.Errorf("pair(6) = %v, order = %v", v, order)
		}
		order = nil
		if got := stepCall(t, ixgotest.Bind(t, i, "Check")).Int(); got != 813 || !slices.Equal(order, []int{7, 6, 5, 4, 3, 2, 1, 0, -1}) {
			t.Errorf("Check() = %d, order = %v", got, order)
		}
	})
}

func TestVariadicNil(t *testing.T) {
	const src = `package main
	import "fmt"
	func absent(v ...any) bool {
		x := v
		var boxed any = v
		return v==nil && nil==x && !(x!=nil) && boxed!=nil
	}
	func forward(v ...any) bool { return absent(v...) }
	func reset(v ...any) bool {
		v=nil
		fmt.Println(v...)
		fmt.Println(fmt.Sprintf("ok",v...))
		return absent(v...)
	}
	func pass(nil ...any) bool {return !absent(nil...)}
	func run() bool {
		fmt.Println(nil...)
		return absent() && absent(nil...) && !absent(nil) && !absent(0) &&
			forward() && !forward(nil) && reset(1) && pass(1)
	}
	`
	var out bytes.Buffer
	checkScript(t, ixgo2.PrintBindings(&out), src, func(t *testing.T, i *ixgo2.Instance) {
		out.Reset()
		if !stepCall(t, ixgotest.Bind(t, i, "run")).Bool() || out.String() != "\n\nok\n" {
			t.Errorf("nil variadic propagation, output %q", out.String())
		}
	})
}

func TestTypedVariadic(t *testing.T) {
	const src = `package main
	import "fmt"
	func ints(prefix string, v ...int) {
		var boxed any = v
		fmt.Println(prefix, v, v == nil, boxed == nil)
	}
	func pass(v ...int) {
		ints("pass", v...)
		v = nil
		ints("reset", v...)
	}
	func flags(v ...bool) { fmt.Println(v, nil == v) }
	func names(v ...string) { fmt.Println(v, v != nil) }
	func numbers(v ...float64) { fmt.Println(v, nil != v) }
	func run() {
		ints("empty")
		ints("nil", nil...)
		pass(9007199254740993.0, 3)
		flags(false, true)
		names("a", "b")
		numbers(7, 2.5)
		numbers(nil...)
	}`
	var out bytes.Buffer
	checkScript(t, ixgo2.PrintBindings(&out), src, func(t *testing.T, i *ixgo2.Instance) {
		out.Reset()
		stepCall(t, ixgotest.Bind(t, i, "run"))
		const want = `empty [] true false
nil [] true false
pass [9007199254740993 3] false false
reset [] true false
[false true] false
[a b] true
[7 2.5] true
[] false
`
		if got := out.String(); got != want {
			t.Errorf("typed variadic output = %q", got)
		}
	})
}
