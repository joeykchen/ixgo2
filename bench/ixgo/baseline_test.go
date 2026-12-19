// This separate module uses only the public API of ixgo.
package baseline

import (
	"reflect"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/bench/workload"
)

type frameCallback struct{ ixgo.DirectFuncVal }

func (f frameCallback) invoke(n int) float64 {
	return f.Call(n).(float64)
}

func init() {
	// Use typed adapters in both directions, as SPX does for hot calls.
	ixgo.RegisterDirectFuncFor(func(v ixgo.DirectFuncVal) func(int) float64 {
		return frameCallback{v}.invoke
	})
	ixgo.RegisterPackage(&ixgo.Package{
		Name:  "sprite",
		Path:  "sprite",
		Funcs: map[string]reflect.Value{"Move": reflect.ValueOf(workload.Move), "SetXYpos": reflect.ValueOf(workload.SetXYpos)},
	})
	ixgo.RegisterDirectCalls("sprite", map[string]ixgo.DirectCallAdapter{
		"SetXYpos": func(c ixgo.DirectCallContext) {
			workload.SetXYpos(ixgo.DirectCallArg[float64](c, 0), ixgo.DirectCallArg[float64](c, 1))
		},
		"Move": func(c ixgo.DirectCallContext) {
			x := ixgo.DirectCallArg[float64](c, 0)
			y := ixgo.DirectCallArg[float64](c, 1)
			c.SetResult(workload.Move(x, y))
		},
	})
}

var frameMode = ixgo.EnableCachedReg | ixgo.SupportMultipleInterp

func loadFrame(t testing.TB, src string) func(int) float64 {
	t.Helper()
	i, err := ixgo.NewContext(frameMode).LoadInterp("frame.go", src)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(i.UnsafeRelease)
	return bindFrame(t, i)
}

func bindFrame(t testing.TB, i *ixgo.Interp) func(int) float64 {
	t.Helper()
	if err := i.RunInit(); err != nil {
		t.Fatal(err)
	}
	// The release used by the compatibility suite predates GetSymbol.
	var fn any
	var ok bool
	if current, found := any(i).(interface {
		GetSymbol(string) (ixgo.Value, bool)
	}); found {
		fn, ok = current.GetSymbol("Frame")
	} else {
		fn, ok = any(i).(interface{ GetFunc(string) (any, bool) }).GetFunc("Frame")
	}
	if !ok {
		t.Fatal("missing Frame")
	}
	return fn.(func(int) float64)
}

func BenchmarkSource(b *testing.B) {
	benchmarkStart(b, func() (*ixgo.Interp, error) {
		return ixgo.NewContext(frameMode).LoadInterp("frame.go", workload.Numeric)
	})
}

func benchmarkStart(b *testing.B, load func() (*ixgo.Interp, error)) {
	workload.BenchmarkStart(b, func(n int) float64 {
		i, err := load()
		if err != nil {
			b.Fatal(err)
		}
		v := bindFrame(b, i)(n)
		i.UnsafeRelease()
		return v
	})
}

func TestFrames(t *testing.T)         { workload.CheckFrames(t, loadFrame) }
func BenchmarkNumeric(b *testing.B)   { workload.BenchmarkNumeric(b, loadFrame) }
func BenchmarkHost(b *testing.B)      { workload.BenchmarkHost(b, loadFrame) }
func BenchmarkTick(b *testing.B)      { workload.BenchmarkTick(b, loadFrame) }
func BenchmarkComposite(b *testing.B) { workload.BenchmarkComposite(b, loadFrame) }
