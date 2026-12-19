package upstream

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// TestDirectFuncAbort and TestDirectFuncResults exercise both the typed
// entry point and the dynamic result slots, including an earlier tuple.
func TestReplayGoFuncAbort(t *testing.T) {
	src := directFunctionSource(t)
	for _, name := range []string{"Void", "Bool", "Int", "Multi"} {
		for _, threshold := range []int{0, 1 << 30} {
			for _, warm := range []int{0, 2} {
				for _, inside := range []bool{false, true} {
					label := fmt.Sprintf("%s/pool=%d/warm=%d/inside=%t", name, threshold, warm, inside)
					t.Run(label, func(t *testing.T) {
						checkGoAbort(t, src, name, threshold, warm, inside)
					})
				}
			}
		}
	}
}

func callGoResults(f any) []any {
	r := reflect.ValueOf(f).Call(nil)
	out := make([]any, len(r))
	for j, v := range r {
		out[j] = v.Interface()
	}
	return out
}

func checkGoAbort(t *testing.T, src, name string, threshold, warm int, inside bool) {
	ctx := ixgo.NewContext(ixgo.EnableCachedReg | ixgo.SupportMultipleInterp)
	ctx.SetLeastCallForEnablePool(threshold)
	ref := loadContext(t, ctx, src)
	// Vary the image and single-step setup independently of the
	// budget on the exported Go function.
	vm := receiverInstance(t, src, compiler.Options{}, threshold == 0)
	p := instructionPair{t, ref, vm, 1}
	type counts struct{ hooks, bodies int }
	var a, b counts
	abort := false
	hooks := func(n *counts, stop func()) (func(), func()) {
		return func() {
			n.hooks++
			if abort {
				stop()
			}
		}, func() { n.bodies++ }
	}
	h, body := hooks(&a, ref.Abort)
	p.run("SetHooks", h, body)
	h, body = hooks(&b, vm.Abort)
	p.call("SetHooks", p.bindCallback(h), p.bindCallback(body))
	original, ok := ref.GetFunc(name)
	if !ok {
		t.Fatal(name)
	}
	entry, err := vm.Bind(name)
	if err != nil {
		t.Fatal(err)
	}
	fn := goFunc(t, entry)
	callBoth := func() {
		t.Helper()
		if want, got := callGoResults(original), callGoResults(fn); !reflect.DeepEqual(want, got) || a != b {
			t.Fatal(want, got, a, b)
		}
	}
	var kept x.Value
	for j := range warm {
		if name == "Multi" && j == 0 {
			p.run(name)
			kept = p.call(name)
		} else {
			callBoth()
		}
	}
	abort = inside
	if !inside {
		ref.Abort()
		vm.Abort()
	}
	for range 3 {
		callBoth()
	}
	want, got := p.run(name), p.call(name).Interface()
	if tuple, ok := want.(ixgo.Tuple); ok {
		want = []any(tuple)
	}
	if !reflect.DeepEqual(want, got) || a != b || b.bodies != warm {
		t.Fatal(want, got, a, b)
	}
	if name == "Multi" && warm > 0 && !reflect.DeepEqual(kept.Interface(), []any{42, true}) {
		t.Fatal(kept)
	}
}
