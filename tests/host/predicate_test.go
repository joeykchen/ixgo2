package host_test

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func framePredicate(fn func(any, any) bool) x.HostSpec {
	return x.HostFunc[func(any, any) bool](func(f x.CallFrame) {
		f.SetBool(0, fn(f.Any(0), f.Any(1)))
	})
}

const predicateWrapper = `
type box struct { v any }
func left(a *box, b any) bool { return equal(a.v, b) }
`

func TestHostPredicate(t *testing.T) {
	// Only the left projection can use the paired adapter. A projected
	// second operand and suspended calls must agree with the ordinary call.
	const script = `import "example/host"
` + predicateWrapper + `
func right(a any, b *box) bool { return equal(a, b.v) }
func check(a any) bool {
    p := &box{a}
    remember(a)
    return equal(a, a) && left(p, a) && right(a, p)
}
func run() bool {
    return check(new(int)) && check(host.ID(42)) && check((*int)(nil)) &&
        check(nil) && !equal(nil, 1)
}`
	var want any
	same := func(a, b any) bool { return a == want && b == want }
	bindings := x.Bindings{
		"example/host.ID": reflect.TypeFor[HostID](),
		"remember":        x.HostFunc[func(any)](func(f x.CallFrame) { want = f.Any(0) }),
		"equal":           framePredicate(same),
	}
	host := x.PublicationHost{Bindings: bindings, Entries: []string{"run"}}
	data := ixgotest.Marshal(t, ixgotest.Compile(t, script, bindings))
	_, manifest, err := host.Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	bindings["equal"] = x.HostPredicate(same)
	loaded, err := host.Load(data, manifest)
	if err != nil {
		t.Fatal(err)
	}
	compiled := ixgotest.Compile(t, script, bindings)
	if !bytes.Equal(data, ixgotest.Marshal(t, compiled)) {
		t.Fatal("predicate changed the script image")
	}
	for _, p := range []*x.Program{compiled, loaded} {
		for _, plan := range p.ExplainPlan() {
			if plan.Name == "check" && plan.DirectHosts == 0 {
				t.Fatalf("missing projected host call: %+v", plan)
			}
		}
		f := ixgotest.Func(t, p, "run")
		if !ixgotest.Call(t, f).Bool() {
			t.Fatal("predicate changed argument identity")
		}
		f.Budget = 1
		result, err := f.Call()
		for err == x.ErrBudget {
			result, err = f.Resume()
		}
		if err != nil || !result.Bool() {
			t.Fatalf("resumed predicate: %v, %v", result, err)
		}
	}
}

func TestHostPredicateCustomFrame(t *testing.T) {
	custom := x.HostSpec{
		GoFunc: x.HostPredicate(func(any, any) bool { panic("ignored signature") }),
		Invoke: func(f x.CallFrame) { f.SetBool(0, true) },
	}
	p := ixgotest.Compile(t, `func run()bool{return test(nil,nil)}`, x.Bindings{"test": custom})
	if !ixgotest.Run(t, p, "run").Bool() {
		t.Fatal("Invoke was skipped")
	}
}

func BenchmarkHostPredicate(b *testing.B) {
	const script = predicateWrapper + `
var item = &box{}
func run(a, b any) int {
    item.v = a
    sum := 0
    for i := 0; i < 64; i++ {
        if left(item, b) { sum++ }
    }
    return sum
}`
	same := func(a, b any) bool { return a == b }
	adapters := x.Bindings{"Frame": framePredicate(same), "Pair": x.HostPredicate(same)}
	for name, adapter := range adapters {
		b.Run(name, func(b *testing.B) {
			p := ixgotest.Compile(b, script, x.Bindings{"equal": adapter})
			f := ixgotest.Func(b, p, "run")
			args := []x.Value{x.Any(42), x.Any(42)}
			b.ReportAllocs()
			for b.Loop() {
				got, err := f.Call(args...)
				if err != nil || got.Int() != 64 {
					b.Fatalf("run: %v, %v", got, err)
				}
			}
		})
	}
}
