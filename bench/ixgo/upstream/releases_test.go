package upstream

import (
	"errors"
	"reflect"
	"runtime"
	"testing"
	"weak"

	"github.com/goplus/ixgo"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

const releaseMode = ixgo.DisableMemo | ixgo.EnableBytecodeDispatch | ixgo.SupportMultipleInterp

func releaseSource(t *testing.T) (string, *ixgo.Interp) {
	t.Helper()
	src := symbolSource(t, "bytecode_test.go", "TestBytecodeReleasesMethods")
	ref, err := ixgo.NewContext(releaseMode).LoadInterp("methods.go", src)
	if err != nil {
		t.Fatal(err)
	}
	return src, ref
}

func checkCollected[T any](t *testing.T, w weak.Pointer[T]) {
	t.Helper()
	for range 3 {
		runtime.GC()
	}
	if w.Value() != nil {
		t.Fatal("released method retained its instance")
	}
}

// ixgo invalidates its method table, while ixgo2 releases one bound handle.
func releasedReference(t *testing.T, ref *ixgo.Interp) (want int) {
	t.Helper()
	typ, ok := ref.GetType("Item")
	if !ok {
		t.Fatal("missing receiver")
	}
	call := valueCaller(t, reflect.Zero(typ))
	want = call()
	if want != 42 {
		t.Fatal(want)
	}
	w := weak.Make(ref)
	reset, ok := any(ref).(interface{ ResetIcall() })
	if !ok {
		t.Fatal("missing ResetIcall")
	}
	reset.ResetIcall()
	checkCollected(t, w)
	defer func() {
		if recover() == nil {
			t.Fatal("reference method remained callable")
		}
	}()
	call()
	return
}

func checkReleasedMethod(t *testing.T, src string, want int) {
	t.Helper()
	p := symbolProgram(t, "methods.go", src)
	for _, budget := range []int{limit, 1} {
		i, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		v, err := i.Named("Item", ixgo2.Int(0))
		if err != nil {
			t.Fatal(err)
		}
		f := bindValue(t, i, v)
		assertValue(t, f, budget, want)
		w := weak.Make(i)
		if err := f.Release(); err != nil {
			t.Fatal(err)
		}
		checkCollected(t, w)
		if _, err := f.Call(); !errors.Is(err, ixgo2.ErrReleased) {
			t.Fatal(err)
		}
	}
}

func TestReplayReleaseMethod(t *testing.T) {
	src, ref := releaseSource(t)
	checkReleasedMethod(t, src, releasedReference(t, ref))
}
