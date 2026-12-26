package host_test

import (
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestInstanceFunc(t *testing.T) {
	get := x.NewInstanceFunc(func(string) string { return "-" })
	score := x.NewInstanceFunc(func() int { return 1 })
	bonus := x.NewInstanceFunc(func() int { return 2 })
	b := x.Bindings{"os.Getenv": get, "score": score, "bonus": bonus}
	p := ixgotest.Compile(t, `
import "os"
var start = os.Getenv("key")
func read() string {
	get := os.Getenv
	return start + "/" + get("later")
}
func points() int { return score()+bonus() }
`, b)
	for _, code := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		i, err := code.Instantiate(x.InstanceConfig{})
		if err != nil {
			t.Fatal(err)
		}
		if err = get.Set(i, func(k string) string { return "i-" + k }); err != nil {
			t.Fatal(err)
		}
		if err = score.Set(i, func() int { return 40 }); err != nil {
			t.Fatal(err)
		}
		if err = i.RunInit(); err != nil {
			t.Fatal(err)
		}
		if got := ixgotest.Invoke(t, i, "read").Text(); got != "i-key/i-later" {
			t.Error(got)
		}
		if got := ixgotest.Run(t, code, "read").Text(); got != "-/-" {
			t.Error(got)
		}
		if got := ixgotest.Invoke(t, i, "points").Int(); got != 42 {
			t.Errorf("instance points %d", got)
		}
		if got := ixgotest.Run(t, code, "points").Int(); got != 3 {
			t.Errorf("default points %d", got)
		}
		if err = get.Set(i, nil); err != nil {
			t.Fatal(err)
		}
		if got := ixgotest.Invoke(t, i, "read").Text(); got != "i-key/-" {
			t.Error(got)
		}
	}
}

func TestInstanceFuncRelink(t *testing.T) {
	const src = "func run(n int) int { return twice(n) }"
	plain := x.Bindings{"twice": func(n int) int { return n * 2 }}
	twice := x.NewInstanceFunc(func(n int) int { return 0 })
	local := x.Bindings{"twice": twice}
	pub := x.PublicationHost{Bindings: plain, Entries: []string{"run"}}
	for _, bindings := range []x.Bindings{plain, local} {
		data, err := x.MarshalEntryPoints(ixgotest.Compile(t, src, bindings), "run")
		if err != nil {
			t.Fatal(err)
		}
		code, m, err := pub.Inspect(data)
		if err != nil {
			t.Fatal(err)
		}
		if got := ixgotest.Run(t, code, "run", x.Int(21)).Int(); got != 42 {
			t.Fatal(got)
		}
		h := pub
		h.Bindings = local
		code, err = h.Load(data, m)
		if err != nil {
			t.Fatal(err)
		}
		i := ixgotest.New(t, code)
		if err := twice.Set(i, func(n int) int { return n + 1 }); err != nil {
			t.Fatal(err)
		}
		run := ixgotest.Bind(t, i, "run")
		if n := testing.AllocsPerRun(30, func() {
			if v, e := run.Call(x.Int(41)); e != nil || v.Int() != 42 {
				t.Fatal(v, e)
			}
		}); n != 0 {
			t.Errorf("warmed call: %g allocations", n)
		}
	}
}

func TestInstanceFuncReentry(t *testing.T) {
	local := x.NewInstanceFunc(func(string) { t.Fatal("unexpected fallback") })
	b := x.Bindings{
		"note": local,
		"visit": x.HostFuncWithContext[func(func() int) int](func(host any, f x.CallFrame) {
			f.SetInt(0, host.(int)+f.Callback(0)()[0].Int())
		}),
	}
	p := ixgotest.Compile(t, `
func guard(b bool) int {if b {note("cold")};return 2}
func run()int{return visit(func()int{return guard(true)})}
`, b)
	for _, code := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		i := newHostInstance(t, code, 40)
		var calls []string
		if err := local.Set(i, func(msg string) { calls = append(calls, msg) }); err != nil {
			t.Fatal(err)
		}
		if got := ixgotest.Invoke(t, i, "guard", x.Bool(true)).Int(); got != 2 {
			t.Fatal(got)
		}
		run := ixgotest.Bind(t, i, "run")
		run.Budget = 1
		v, err := run.Call()
		for k := 0; err == x.ErrBudget && k < 100; k++ {
			v, err = run.Resume()
		}
		if err != nil || v.Int() != 42 || !slices.Equal(calls, []string{"cold", "cold"}) {
			t.Fatal(v, err, calls)
		}
	}
}

func TestInvalidInstanceFunc(t *testing.T) {
	for _, bad := range []any{
		x.NewInstanceFunc(1), x.NewInstanceFunc((func())(nil)),
		x.NewInstanceFunc(func(func()) {}), (*x.InstanceFunc[func()])(nil),
	} {
		if _, err := x.NewEnv(x.LoadOptions{}, x.Bindings{"invalid": bad}); err == nil {
			t.Errorf("accepted %T", bad)
		}
	}
}
