package host_test

import (
	"bytes"
	"maps"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestHostGetter(t *testing.T) {
	const script = `import "example/host"
func check(v any) bool {
    remember(v)
    pred := same
    return same(v) && pred(v) && size(v) == -5 && score(v) == 1.5 && label(v) == "ok"
}
func run() bool {
    return check(new(int)) && check(host.ID(42)) && check((*int)(nil)) && check(nil)
}`
	var want any
	check := func(v any) {
		t.Helper()
		if v != want {
			t.Fatalf("getter argument = %T(%v), frame saw %T(%v)", v, v, want, want)
		}
	}
	same := func(v any) bool { return v == want }
	size := func(v any) int { check(v); return -5 }
	score := func(v any) float64 { check(v); return 1.5 }
	label := func(v any) string { check(v); return "ok" }
	frames := x.Bindings{
		"example/host.ID": reflect.TypeFor[HostID](),
		"remember":        x.HostFunc[func(any)](func(f x.CallFrame) { want = f.Any(0) }),
		"same":            x.HostFunc[func(any) bool](func(f x.CallFrame) { f.SetBool(0, same(f.Any(0))) }),
		"size":            x.HostFunc[func(any) int](func(f x.CallFrame) { f.SetInt(0, size(f.Any(0))) }),
		"score":           x.HostFunc[func(any) float64](func(f x.CallFrame) { f.SetFloat64(0, score(f.Any(0))) }),
		"label":           x.HostFunc[func(any) string](func(f x.CallFrame) { f.SetString(0, label(f.Any(0))) }),
	}
	getters := maps.Clone(frames)
	getters["same"] = x.HostGetter[bool](same)
	getters["size"] = x.HostGetter[int](size)
	getters["score"] = x.HostGetter[float64](score)
	getters["label"] = x.HostGetter[string](label)
	checkFrameAdapters(t, script, frames, getters)
}

func checkFrameAdapters(t *testing.T, script string, frames, adapters x.Bindings) {
	t.Helper()
	var image []byte
	for _, pair := range [][2]x.Bindings{{frames, adapters}, {adapters, frames}} {
		src, dst := pair[0], pair[1]
		p := ixgotest.Compile(t, script, src)
		ixgotest.CheckRun(t, p)
		data := ixgotest.Marshal(t, p)
		if image != nil && !bytes.Equal(data, image) {
			t.Fatal("adapter changed the script image")
		}
		image = data
		host := x.PublicationHost{Bindings: src, Entries: []string{"run"}}
		_, manifest, err := host.Inspect(data)
		if err != nil {
			t.Fatal(err)
		}
		host.Bindings = dst
		p, err = host.Load(data, manifest)
		if err != nil {
			t.Fatal(err)
		}
		ixgotest.CheckRun(t, p)
	}
}

func TestHostGetterCustomFrame(t *testing.T) {
	custom := x.HostSpec{
		GoFunc: x.HostGetter[bool](func(any) bool { panic("ignored signature") }),
		Invoke: func(f x.CallFrame) { f.SetBool(0, true) },
	}
	ixgotest.CheckRun(t, ixgotest.Compile(t, `func run() bool { return read(nil) }`, x.Bindings{"read": custom}))
}

func BenchmarkHostGetter(b *testing.B) {
	const script = `func run(v any) int {
    sum := 0
    for i := 0; i < 64; i++ { if read(v) { sum++ } }
    return sum
}`
	read := func(v any) bool { return v != nil }
	for name, adapter := range (x.Bindings{
		"Frame":  x.HostFunc[func(any) bool](func(f x.CallFrame) { f.SetBool(0, read(f.Any(0))) }),
		"Getter": x.HostGetter[bool](read),
	}) {
		b.Run(name, func(b *testing.B) {
			p := ixgotest.Compile(b, script, x.Bindings{"read": adapter})
			f, arg := ixgotest.Func(b, p, "run"), x.Any(42)
			b.ReportAllocs()
			for b.Loop() {
				if v, err := f.Call(arg); err != nil || v.Int() != 64 {
					b.Fatal(v, err)
				}
			}
		})
	}
}
