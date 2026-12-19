package upstream

import (
	"reflect"
	"sync"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func goFunc(t testing.TB, f *x.Func) any {
	t.Helper()
	value, err := f.GoFunc()
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func (p instructionPair) goCallbacks(factory string, args ...x.Value) []any {
	p.t.Helper()
	out := p.call(factory, args...).Anys()
	for j, v := range out {
		out[j] = goFunc(p.t, p.bindCallback(v).Func())
	}
	return out
}

// TestDirectFuncs exercises real Go function values, including callbacks
// explicitly passed to a different interpreter. Each must keep its owner.
func TestReplayGoFuncs(t *testing.T) {
	src := directFunctionSource(t)
	eachCallbackProgram(t, src, "", nil, func(t *testing.T, i *x.Instance, budget int) {
		p := instructionPair{t, loadReference(t, src), i, budget}
		ref := p.run("MakeFuncs", 0).([]any)
		stop := new(int)
		halt := func() { panic(stop) }
		original := p.run("Stop", halt).(func())
		exposed := goFunc(t, p.call("Stop", p.bindCallback(halt)).Func()).(func())
		for range 3 {
			if want, got := callbackPanic(original), callbackPanic(exposed); want != stop || got != want {
				t.Fatal(want, got)
			}
		}
		cb := p.goCallbacks("MakeFuncs", x.Int(0))
		for range 4 {
			ref[0].(func())()
			cb[0].(func())()
			if cb[1].(func() bool)() != ref[1].(func() bool)() {
				t.Fatal("direct call changed the wrong closure")
			}
			p.run("InvokeVoid", ref[0])
			p.call("InvokeVoid", p.bindCallback(cb[0]))
			if want, got := p.run("InvokeBool", ref[1]), p.call("InvokeBool", p.bindCallback(cb[1])).Bool(); want != true || got != want {
				t.Fatal(want, got)
			}
		}
		other := instructionPair{t, loadReference(t, src), receiverInstance(t, src, compiler.Options{}, true), budget}
		other.run("InvokeVoid", ref[0])
		other.call("InvokeVoid", other.bindCallback(cb[0]))
		if want, got := other.run("InvokeBool", ref[1]), other.call("InvokeBool", other.bindCallback(cb[1])).Bool(); want != false || got != want {
			t.Fatal(want, got)
		}
		if got, want := cb[2].(func() int)(), ref[2].(func() int)(); got != 9 || got != want {
			t.Fatal(got, want)
		}
		withArgs := func(set []any) []any {
			set[0].(func(int))(3)
			return []any{set[1].(func(int) int)(2), set[2].(func(int) bool)(1)}
		}
		if want, got := withArgs(p.run("MakeArgFuncs", 1).([]any)), withArgs(p.goCallbacks("MakeArgFuncs", x.Int(1))); !reflect.DeepEqual(want, got) {
			t.Fatal(want, got)
		}
		fallback := func(set []any) []any {
			n, ok := set[3].(func() (int, bool))()
			return []any{reflect.ValueOf(set[0]).Call(nil)[0].Bool(), set[1].(func(int) int)(41), set[2].(func(...int) int)(20, 22), n, ok}
		}
		if want, got := fallback(p.run("Fallbacks").([]any)), fallback(p.goCallbacks("Fallbacks")); !reflect.DeepEqual(want, got) {
			t.Fatal(want, got)
		}
	})
}

// The reference shares one interpreter. ixgo2 workers share the program
// and each own an instance, including the closures returned by MakeFuncs.
func TestReplayGoFuncWorkers(t *testing.T) {
	src := directFunctionSource(t)
	const workers, calls = 8, 100
	compiled, err := compiler.Compile("main.go", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, program := range []*x.Program{compiled, cachedProgram(t, compiled)} {
		ref := loadReference(t, src)
		var sets [workers][2][]any
		for j := range sets {
			p := instructionPair{t, ref, matrixInstance(t, program), limit}
			sets[j] = [2][]any{p.run("MakeFuncs", j).([]any), p.goCallbacks("MakeFuncs", x.Int(j))}
		}
		var wg sync.WaitGroup
		for j, pair := range sets {
			wg.Go(func() {
				for n := 1; n <= calls; n++ {
					for _, cb := range pair {
						cb[0].(func())()
						if cb[1].(func() bool)() != ((j+n)%2 == 0) {
							t.Errorf("worker %d call %d", j, n)
							return
						}
					}
				}
			})
		}
		wg.Wait()
		for j, pair := range sets {
			for _, cb := range pair {
				if v := cb[2].(func() int)(); v != j+calls {
					t.Fatal(j, v)
				}
			}
		}
	}
}
