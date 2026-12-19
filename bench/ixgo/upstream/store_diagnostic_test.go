package upstream

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

const nilStoreFile = "nil_store.go"

func TestReplayNilPointerStoreDiagnostics(t *testing.T) {
	sources := scriptsFor(scanCorpus(t), "execution_test.go", "TestNilPointerStoreDiagnostics", "main")
	if len(sources) != 1 {
		t.Fatal("expected nil pointer stores", len(sources))
	}
	src := sources[0]
	p, err := compiler.Compile(nilStoreFile, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []ixgo.Mode{0, ixgo.EnableInstructionExecution, ixgo.EnableBytecodeDispatch} {
		for _, hook := range []bool{false, true} {
			for _, budget := range []int{limit, 1} {
				t.Run(fmt.Sprintf("%d/hook=%v/budget=%d", mode, hook, budget), func(t *testing.T) {
					replayNilStores(t, src, p, mode, hook, budget)
				})
			}
		}
	}
}

func replayNilStores(t *testing.T, src string, p *ixgo2.Program, mode ixgo.Mode, hook bool, budget int) {
	const message = "runtime error: invalid memory address or nil pointer dereference"
	ctx := ixgo.NewContext(ixgo.DisableMemo | mode)
	ctx.SetLeastCallForEnablePool(0)
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	var want, got observedDelivery
	if hook {
		want.observeReference(ctx, nil)
		got.observeInstance(i, nil)
	}
	ref, err := ctx.LoadInterp(nilStoreFile, src)
	if err != nil {
		t.Fatal(err)
	}
	defer ref.UnsafeRelease()
	// Keep each bound function alive across good and failing invocations.
	funcs := map[string]*ixgo2.Func{}
	for _, name := range []string{"Computed", "Constant", "Zero", "Object", "Recover"} {
		f, err := i.Bind(name)
		if err != nil {
			t.Fatal(err)
		}
		funcs[name] = f
	}
	check := func(name string, line int, result any, args []any, values ...ixgo2.Value) {
		t.Helper()
		want.events, got.events = nil, nil
		a, ea := ref.RunFunc(name, args...)
		b, eb := invoke(funcs[name], budget, values...)
		if !slices.Equal(want.events, got.events) {
			t.Fatalf("%s: ixgo=%v ixgo2=%v", name, want.events, got.events)
		}
		if line == 0 {
			if ea != nil || eb != nil || a != result || b.Interface() != result {
				t.Fatalf("%s: ixgo=%v,%v ixgo2=%v,%v", name, a, ea, b.Interface(), eb)
			}
			return
		}
		var pe *ixgo2.PanicError
		if ea == nil || ea.Error() != message || !errors.As(eb, &pe) || pe.Message() != message || pe.Function != name || pe.Position.Filename != nilStoreFile || pe.Position.Line != line {
			t.Fatalf("%s: ixgo=%v ixgo2=%v", name, ea, eb)
		}
		if hook && (len(want.events) == 0 || want.events[0].pos != pe.Position.String()) {
			t.Fatalf("%s events=%v error=%v", name, want.events, eb)
		}
	}
	for range 3 {
		var x, y int
		check("Computed", 0, nil, []any{&x, 9}, ixgo2.Pointer(&y), ixgo2.Int(9))
		if x != 10 || y != 10 {
			t.Fatal(x, y)
		}
		check("Computed", 2, nil, []any{(*int)(nil), 2}, ixgo2.Pointer[int](nil), ixgo2.Int(2))
		check("Constant", 3, nil, []any{(*int)(nil)}, ixgo2.Pointer[int](nil))
		check("Zero", 4, nil, []any{(*any)(nil)}, ixgo2.AnyPointer(nil))
		check("Object", 5, nil, []any{(*string)(nil), "value"}, ixgo2.Pointer[string](nil), ixgo2.String("value"))
		check("Recover", 0, 42, nil)
	}
}
