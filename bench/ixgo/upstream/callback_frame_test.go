package upstream

import (
	"fmt"
	"os"
	"runtime"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// The host sees ixgo's panic wrapper or ixgo2's original payload.
func callbackPanic(fn func()) (v any) {
	defer func() {
		v = recover()
		if p, ok := v.(ixgo.PanicError); ok {
			v = p.Value
		}
	}()
	fn()
	return nil
}

// Only one goroutine operates on the instance at a time. The first
// callback is inside a defer when the second starts and finishes.
func checkDeferredReentry(t *testing.T, reenter func(int, func(func())) int) {
	t.Helper()
	ready, resume := make(chan struct{}), make(chan struct{})
	host := func(child func()) {
		if v := callbackPanic(child); v != "inner" {
			t.Errorf("nested panic = %v", v)
		}
	}
	done := make(chan int, 1)
	go func() {
		defer close(done)
		done <- reenter(1, func(child func()) {
			close(ready)
			<-resume
			host(child)
		})
	}()
	select {
	case n := <-done:
		t.Fatalf("first call returned %d before entering defer", n)
	case <-ready:
	}
	defer func() {
		close(resume)
		if n := <-done; n != 1 {
			t.Errorf("first call recovered %d", n)
		}
	}()
	if n := reenter(2, host); n != 2 {
		t.Errorf("second call recovered %d", n)
	}
}

func checkDeferredExit(t *testing.T, exit func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if v := callbackPanic(exit); v != nil {
			t.Errorf("unexpected panic: %v", v)
		} else {
			t.Error("returned after Goexit")
		}
	}()
	<-done
}

func TestReplayCallbackFrames(t *testing.T) {
	sources := scriptsFor(scanCorpus(t), "callback_frame_test.go", "callbackForTest", "main")
	if len(sources) == 0 && os.Getenv("IXGO_SUITE") != "local" {
		t.Skip("fixture absent from this ixgo release")
	}
	if len(sources) != 1 {
		t.Fatal("callback fixtures", len(sources))
	}
	src := sources[0]
	t.Run("ixgo", func(t *testing.T) {
		ctx := ixgo.NewContext(ixgo.SupportMultipleInterp | ixgo.EnableCachedReg)
		ctx.SetLeastCallForEnablePool(0)
		i := loadContext(t, ctx, src)
		outer, _ := i.GetFunc("Outer")
		exit, _ := i.GetFunc("Exit")
		reenter, _ := i.GetFunc("Reenter")
		if v := callbackPanic(outer.(func())); v != "inner" {
			t.Fatal(v)
		}
		checkDeferredExit(t, func() { exit.(func(func()))(runtime.Goexit) })
		checkDeferredReentry(t, reenter.(func(int, func(func())) int))
	})
	// Bind real host functions as script arguments in a separate input file.
	var host func(func())
	hosts := x.Bindings{"exitHost": runtime.Goexit, "callbackHost": func(child func()) { host(child) }}
	const inputs = "var stop=exitHost; var visit=callbackHost"
	eachCallbackProgram(t, src, inputs, hosts, func(t *testing.T, i *x.Instance, budget int) {
		_, err := instructionCall(t, i, budget, "Outer")
		if p, ok := err.(*x.PanicError); !ok || p.Value != "inner" {
			t.Fatal(err)
		}
		f, err := i.Bind("Exit")
		if err != nil {
			t.Fatal(err)
		}
		stop, _ := i.Global("stop")
		checkDeferredExit(t, func() { _, _ = invoke(f, budget, stop) })
		if n, err := len(f.Stack()), f.Release(); n != 0 || err != nil {
			t.Errorf("Goexit left %d frames, release: %v", n, err)
		}
		visit, _ := i.Global("visit")
		var calls [2]*x.Func
		for k := range calls {
			calls[k], err = i.Bind("Reenter")
			if err != nil {
				t.Fatal(err)
			}
		}
		checkDeferredReentry(t, func(n int, h func(func())) int {
			previous := host
			host = h
			defer func() { host = previous }()
			v, err := invoke(calls[n-1], budget, x.Int(n), visit)
			if err != nil {
				t.Error(err)
				return 0
			}
			return v.Int()
		})
	})
}

func eachCallbackProgram(t *testing.T, src, inputs string, hosts x.Bindings, check func(*testing.T, *x.Instance, int)) {
	t.Helper()
	files := map[string]string{"callback.go": src, "inputs.go": "package main;" + inputs}
	p, err := compiler.CompileFiles(files, hosts)
	if err != nil {
		t.Fatal(err)
	}
	data, err := x.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	q, err := (x.LoadOptions{}).LoadBytecode(data, hosts)
	if err != nil {
		t.Fatal(err)
	}
	for j, program := range []*x.Program{p, q} {
		for _, budget := range []int{limit, 1} {
			t.Run(fmt.Sprintf("loaded=%t/budget=%d", j != 0, budget), func(t *testing.T) {
				check(t, matrixInstance(t, program), budget)
			})
		}
	}
}
