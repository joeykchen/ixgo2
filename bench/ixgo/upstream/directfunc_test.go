package upstream

import (
	"reflect"
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func directFunctionSource(t *testing.T) string {
	t.Helper()
	sources := scriptsFor(scanCorpus(t), "direct_func_test.go", "newDirectFuncInterp", "main")
	if len(sources) != 1 {
		t.Fatalf("factory sources %d", len(sources))
	}
	return sources[0]
}

// The ordinary main is empty. Exercise the function values made by the
// original factory, through both interpreters' public embedding APIs.
func TestReplayDirectFunctions(t *testing.T) {
	src := directFunctionSource(t)
	run := (instructionPair{t: t, ref: loadReference(t, src)}).run
	items := run("MakeFuncs", 1).([]any)
	names := run("PointerNames", items[0], items[1]).([]string)
	if !slices.Equal(names, []string{"main.MakeFuncs.func1", "main.MakeFuncs.func2"}) {
		t.Fatal(names)
	}
	run("InvokeVoid", items[0])
	if !run("InvokeBool", items[1]).(bool) || items[2].(func() int)() != 2 {
		t.Fatal("reference state")
	}
	fallbacks := run("Fallbacks").([]any)
	val, ok := fallbacks[3].(func() (int, bool))()
	want := []any{reflect.ValueOf(fallbacks[0]).Call(nil)[0].Bool(), fallbacks[1].(func(int) int)(41), fallbacks[2].(func(...int) int)(20, 22), []any{val, ok}}
	if !reflect.DeepEqual(want, []any{true, 42, 42, []any{42, true}}) {
		t.Fatal(want)
	}
	prog, err := compiler.Compile("main.go", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		f := replayFixture{pkg: prog}
		if err := f.reset(budget); err != nil {
			t.Fatal(err)
		}
		callbacks := func(name string, args ...ixgo2.Value) []ixgo2.Value {
			var result []ixgo2.Value
			for _, x := range f.call(name, args...).Anys() {
				v, err := f.inst.BindCallback(x)
				if err != nil {
					t.Fatal(err)
				}
				result = append(result, v)
			}
			return result
		}
		call := func(cb ixgo2.Value, args ...ixgo2.Value) any {
			v, err := invoke(cb.Func(), budget, args...)
			if err != nil {
				t.Fatal(err)
			}
			return v.Interface()
		}
		c := callbacks("MakeFuncs", ixgo2.Int(1))
		if got := f.call("PointerNames", c[0], c[1]).Interface(); !reflect.DeepEqual(got, names) {
			t.Fatalf("names %v", got)
		}
		f.call("InvokeVoid", c[0])
		if !f.call("InvokeBool", c[1]).Bool() || call(c[2]) != 2 {
			t.Fatal("closure state")
		}
		g := callbacks("Fallbacks")
		got := []any{call(g[0]), call(g[1], ixgo2.Int(41)), call(g[2], ixgo2.Int(20), ixgo2.Int(22)), call(g[3])}
		if !reflect.DeepEqual(got, want) {
			t.Fatal(got)
		}
	}
}

// TestDirectFuncs and BenchmarkDirectFunc use native adapters whose
// result is itself the result of a call back into the suspended script.
func TestReplayCallbackResults(t *testing.T) {
	src := directFunctionSource(t)
	do := func(f func()) { f() }
	pred := func(f func() bool) bool { return f() }
	next := func(f func() int) int { return f() }
	hosts := ixgo2.Bindings{"Do": do, "Pred": pred, "Next": next}
	const driver = `
 func Signature()bool{return Signatures(Do,Pred)}
 func Counter()func()int{return CreateAndCallInt(Next)}
 func Toggle()func()bool{return CreateAndCallBool(Pred)}
 `
	eachCallbackProgram(t, src, driver, hosts, func(t *testing.T, i *ixgo2.Instance, budget int) {
		p := instructionPair{t, loadReference(t, src), i, budget}
		if want, got := p.run("Signatures", do, pred), p.call("Signature").Bool(); want != true || got != want {
			t.Fatal(want, got)
		}
		count := p.run("CreateAndCallInt", next).(func() int)
		toggle := p.run("CreateAndCallBool", pred).(func() bool)
		a, b := p.call("Counter").Func(), p.call("Toggle").Func()
		for n := 1; n <= 6; n++ {
			got, e := invoke(a, budget)
			if want := count(); e != nil || got.Int() != want || want != n {
				t.Fatal(n, got, want, e)
			}
			got, e = invoke(b, budget)
			if want := toggle(); e != nil || got.Bool() != want || want != (n%2 == 0) {
				t.Fatal(n, got, want, e)
			}
		}
	})
}

func (p instructionPair) bindCallback(fn any) ixgo2.Value {
	p.t.Helper()
	v, err := p.vm.BindCallback(fn)
	if err != nil {
		p.t.Fatal(err)
	}
	return v
}

func (p instructionPair) invokeCallback(fn *ixgo2.Func) ixgo2.Value {
	p.t.Helper()
	v, err := invoke(fn, p.budget)
	if err != nil {
		p.t.Fatal(err)
	}
	return v
}

// Pass native functions at call time, without predeclaring bindings.
func TestReplayNativeCallbacks(t *testing.T) {
	src := directFunctionSource(t)
	eachCallbackProgram(t, src, "", nil, func(t *testing.T, i *ixgo2.Instance, budget int) {
		p := instructionPair{t, loadReference(t, src), i, budget}
		bind := p.bindCallback
		check := func(name string, want, got, expected any) {
			t.Helper()
			if want != expected || got != want {
				t.Fatalf("%s: ixgo=%v ixgo2=%v expected=%v", name, want, got, expected)
			}
		}

		var a, b int
		p.run("InvokeVoid", func() { a++ })
		p.call("InvokeVoid", bind(func() { b++ }))
		check("InvokeVoid", a, b, 1)
		p.run("InvokeInt", func(n int) { a = n }, 9)
		p.call("InvokeInt", bind(func(n int) { b = n }), ixgo2.Int(9))
		check("InvokeInt", a, b, 9)
		truth := func() bool { return true }
		next := func(n int) int { return n + 1 }
		seven := func(n int) bool { return n == 7 }
		do := func(f func()) { f() }
		pred := func(f func() bool) bool { return f() }
		check("InvokeBool", p.run("InvokeBool", truth), p.call("InvokeBool", bind(truth)).Bool(), true)
		check("InvokeIntInt", p.run("InvokeIntInt", next, 41), p.call("InvokeIntInt", bind(next), ixgo2.Int(41)).Int(), 42)
		check("InvokeIntBool", p.run("InvokeIntBool", seven, 7), p.call("InvokeIntBool", bind(seven), ixgo2.Int(7)).Bool(), true)
		host := bind(do)
		check("Signatures", p.run("Signatures", do, pred), p.call("Signatures", host, bind(pred)).Bool(), true)
		ref := p.run("Reentrant", do, 0).(func() bool)
		vm := p.call("Reentrant", host, ixgo2.Int(0)).Func()
		for _, even := range []bool{false, true} {
			check("Reentrant", ref(), p.invokeCallback(vm).Bool(), even)
		}
	})
}

func TestReplayNativeCallbackRecover(t *testing.T) {
	// Exercise the original Panic closure across another host boundary.
	src := directFunctionSource(t) + `
    func Relay(host func(func()), deferred bool) func() {
        return func(){
            if deferred {defer host(Panic(nil));return}
            host(Panic(nil))
        }
    }
    `
	eachCallbackProgram(t, src, "", nil, func(t *testing.T, i *ixgo2.Instance, budget int) {
		p := instructionPair{t, loadReference(t, src), i, budget}
		checkPanic := func(name string, ref func(), vm *ixgo2.Func, payload any) {
			t.Helper()
			want := callbackPanic(func() { ref(); t.Errorf("ixgo %s did not panic", name) })
			_, err := invoke(vm, budget)
			fault, ok := err.(*ixgo2.PanicError)
			if !ok || want != payload || fault.Value != want {
				t.Errorf("%s: ixgo=%#v ixgo2=%#v expected=%#v", name, want, err, payload)
			}
		}
		for _, x := range []any{"panic", nil} {
			var a, b int
			mark := p.run("RecoverVoid", x, func() { a++ }).(func())
			void := p.call("RecoverVoid", ixgo2.Any(x), p.bindCallback(func() { b++ })).Func()
			recovered := p.run("RecoverBool", x).(func() bool)
			boolean := p.call("RecoverBool", ixgo2.Any(x)).Func()
			for n := 1; n <= 3; n++ {
				mark()
				p.invokeCallback(void)
				if want, got := recovered(), p.invokeCallback(boolean).Bool(); !want || got != want || a != n || b != a {
					t.Fatalf("recover(%v) #%d: ixgo=(%d,%t) ixgo2=(%d,%t)", x, n, a, want, b, got)
				}
			}
			checkPanic("Panic", p.run("Panic", x).(func()), p.call("Panic", ixgo2.Any(x)).Func(), x)
		}

		do := func(f func()) { f() }
		for _, deferred := range []bool{false, true} {
			original := p.run("Relay", do, deferred).(func())
			bound := p.call("Relay", p.bindCallback(do), ixgo2.Bool(deferred)).Func()
			checkPanic("Relay", original, bound, nil)
		}
		ref := p.run("DeferredReentry", do).(func() bool)
		vm := p.call("DeferredReentry", p.bindCallback(do)).Func()
		if want, got := ref(), p.invokeCallback(vm).Bool(); !want || got != want {
			t.Fatal("DeferredReentry", want, got)
		}

		sentinel := new(int)
		stop := func() { panic(sentinel) }
		stopRef := p.run("Stop", stop).(func())
		stopVM := p.call("Stop", p.bindCallback(stop)).Func()
		for range 3 {
			checkPanic("Stop", stopRef, stopVM, sentinel)
		}
		ok := func() bool { return true }
		if want, got := p.run("InvokeBool", ok), p.call("InvokeBool", p.bindCallback(ok)).Bool(); want != true || got != want {
			t.Fatal("after Stop", want, got)
		}
	})
}
