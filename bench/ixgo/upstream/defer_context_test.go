package upstream

import (
	"testing"

	"github.com/goplus/ixgo"
	x "github.com/joeykchen/ixgo2/runtime"
)

// A host callback is parked inside an unrelated defer while a second
// entry recovers its outer panic across three callback invocations.
type deferredHost struct {
	ready, resume chan struct{}
	calls         int
	panics        []any
}

func (h *deferredHost) hold()  { close(h.ready); <-h.resume }
func (h *deferredHost) count() { h.calls++ }
func (h *deferredHost) visit(callback func()) {
	for range 3 {
		h.panics = append(h.panics, callbackPanic(callback))
	}
}

func (h *deferredHost) check(t *testing.T, hold func() error, run func(bool, bool) (any, error)) {
	t.Helper()
	h.ready, h.resume = make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- hold() }()
	select {
	case err := <-done:
		t.Fatalf("Hold returned before the callback: %v", err)
	case <-h.ready:
	}
	defer func() {
		close(h.resume)
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for _, nested := range []bool{false, true} {
		for _, fail := range []bool{false, true} {
			h.calls, h.panics = 0, h.panics[:0]
			got, err := run(nested, fail)
			want := 3
			if nested {
				want *= 2
			}
			if err != nil || got != "outer" || h.calls != want || len(h.panics) != 3 {
				t.Fatalf("nested=%t fail=%t: got %v err=%v calls=%d panics=%v", nested, fail, got, err, h.calls, h.panics)
			}
			for _, v := range h.panics {
				if (fail && v != "callback") || (!fail && v != nil) {
					t.Fatalf("fail=%t: panic %v", fail, v)
				}
			}
		}
	}
}

func TestReplayDeferContext(t *testing.T) {
	sources := scriptsFor(scanCorpus(t), "direct_call_test.go", "TestDeferContext", "main")
	if len(sources) != 1 {
		t.Fatal("defer fixtures", len(sources))
	}
	src := sources[0]
	var h deferredHost
	t.Run("ixgo", func(t *testing.T) {
		ctx := ixgo.NewContext(ixgo.SupportMultipleInterp | ixgo.EnableCachedReg)
		ctx.SetLeastCallForEnablePool(0)
		i := loadContext(t, ctx, src)
		h.check(t, func() error {
			_, err := i.RunFunc("Hold", h.hold)
			return err
		}, func(nested, fail bool) (any, error) {
			return i.RunFunc("Deferred", h.visit, h.count, nested, fail)
		})
	})
	hosts := x.Bindings{"holdHost": h.hold, "visitHost": h.visit, "countHost": h.count}
	const inputs = "var stop=holdHost;var visit=visitHost;var count=countHost"
	eachCallbackProgram(t, src, inputs, hosts, func(t *testing.T, i *x.Instance, budget int) {
		stop, _ := i.Global("stop")
		visit, _ := i.Global("visit")
		count, _ := i.Global("count")
		wait, err := i.Bind("Hold")
		if err != nil {
			t.Fatal(err)
		}
		f, err := i.Bind("Deferred")
		if err != nil {
			t.Fatal(err)
		}
		h.check(t, func() error {
			_, err := invoke(wait, budget, stop)
			return err
		}, func(nested, fail bool) (any, error) {
			v, e := invoke(f, budget, visit, count, x.Bool(nested), x.Bool(fail))
			return v.Interface(), e
		})
		for _, fn := range []*x.Func{wait, f} {
			if n, err := len(fn.Stack()), fn.Release(); n != 0 || err != nil {
				t.Fatal(n, err)
			}
		}
	})
}
