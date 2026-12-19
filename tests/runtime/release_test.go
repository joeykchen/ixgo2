package runtime_test

import (
	"errors"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReleaseCallback(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `
    var saved func()int
    func Make() func()int{return func()int{return 42}}
    func Store(f func()int){saved=f}
    func Fire()int{return saved()}`, nil))
	makeFn, store := ixgotest.Bind(t, i, "Make"), ixgotest.Bind(t, i, "Store")
	v := ixgotest.Call(t, makeFn)
	alias := v
	ixgotest.Call(t, store, v)
	if err := v.Func().Release(); err != nil {
		t.Fatal(err)
	}
	f := alias.Func()
	if _, err := f.Call(); !errors.Is(err, x.ErrReleased) {
		t.Fatal(err)
	}
	if _, err := f.Resume(); !errors.Is(err, x.ErrReleased) {
		t.Fatal(err)
	}
	if _, err := store.Call(alias); !errors.Is(err, x.ErrReleased) {
		t.Fatal(err)
	}
	if err := f.Cancel(); err != nil {
		t.Fatal(err)
	}
	if err := f.Release(); err != nil {
		t.Fatal(err)
	}
	if got := ixgotest.Invoke(t, i, "Fire").Int(); got != 42 {
		t.Fatal(got)
	}
	ixgotest.Call(t, store, ixgotest.Call(t, makeFn))
}

func TestReleaseBusy(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `func Frame() int{pause();return 42}`, x.Bindings{"pause": x.Yield{}}))
	f := ixgotest.Bind(t, i, "Frame")
	i.SetDebug(func(x.DebugInfo) {
		if err := f.Release(); !errors.Is(err, x.ErrBusy) {
			t.Fatalf("running: %v", err)
		}
	})
	if _, err := f.Call(); !errors.Is(err, x.ErrYield) {
		t.Fatal(err)
	}
	i.SetDebug(nil)
	if err := f.Release(); !errors.Is(err, x.ErrBusy) {
		t.Fatalf("suspended: %v", err)
	}
	if v, err := f.Resume(); err != nil || v.Int() != 42 {
		t.Fatal(v, err)
	}
	if err := f.Release(); err != nil {
		t.Fatal(err)
	}
}

// A call can win, lose or overlap Release. In particular, racing the
// entry check against Release must never expose a half-cleared handle.
func TestReleaseDuringEntry(t *testing.T) {
	i := ixgotest.New(t, ixgotest.Compile(t, `func Value()int{return 42}`, nil))
	for range 32 {
		f := ixgotest.Bind(t, i, "Value")
		done := make(chan error, 1)
		go func() { done <- f.Release() }()
		v, callErr := f.Call()
		releaseErr := <-done
		if releaseErr != nil && releaseErr != x.ErrBusy {
			t.Fatal(releaseErr)
		}
		switch callErr {
		case nil:
			if v.Int() != 42 {
				t.Fatal(v)
			}
		case x.ErrReleased, x.ErrBusy:
			if releaseErr != nil {
				t.Fatal(callErr, releaseErr)
			}
		default:
			t.Fatal(callErr)
		}
	}
}
