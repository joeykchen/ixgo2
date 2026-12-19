package upstream

import (
	"go/token"
	"go/types"
	"reflect"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayDebugReferences(t *testing.T) {
	report := scanCorpus(t)
	root := mainScript(t, report, "execution_test.go", "executionTestSource").Source
	for _, tc := range []struct {
		name, entry, variable string
		input                 int
	}{
		{"TestSetDebugAfterCompilation", "Root", "n", 41},
		{"TestExecutionFilterPreservesDebugCallbacks", "Root", "n", 41},
		{"TestDirectClosureDebugObservability", "Run", "f", 7},
		{"TestDeferClosureDebugObservability", "Run", "f", 42},
		{"TestNativeCallbackFunctionNames", "Run", "n", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, entry := root, tc.entry
			if entry == "Run" {
				src = instructionSource(t, report, tc.name)
			}
			filter := tc.name == "TestExecutionFilterPreservesDebugCallbacks"
			variable, input := tc.variable, tc.input
			for _, preinstalled := range []bool{false, true} {
				for _, budget := range []int{1, limit} {
					var filtered, emitted, old int
					filterFn := func(token.Position) bool { filtered++; return !filter }
					tr := x.NewExecutionTracker(func(x.ExecutionPosition) { emitted++ }, x.ExecutionOptions{Filter: filterFn})
					defer tr.Close()
					i := trackedInstance(t, src, nil, tr)
					f, e := i.Bind(entry)
					if e != nil {
						t.Fatal(e)
					}
					c := ixgo.NewContext(ixgo.DisableMemo)
					rt := ixgo.NewExecutionTracker(func(ixgo.ExecutionPosition) { emitted++ }, ixgo.ExecutionOptions{Filter: filterFn})
					defer rt.Close()
					c.SetExecutionTracker(rt)
					if preinstalled {
						c.SetDebug(func(*ixgo.DebugInfo) { old++ })
						i.SetDebug(func(x.DebugInfo) { old++ })
					} else {
						c.SetDebug(nil)
					}
					ref := loadContext(t, c, src)
					ref.RunFunc(entry, input)
					before := old
					invoke(f, budget, x.Int(input))
					if preinstalled && (before == 0 || before == old) {
						t.Fatal("missing original callback")
					}
					before = old
					type read struct {
						typ   reflect.Type
						calls int
						empty bool
					}
					var got, want read
					check := func(r *read, owner string, addr bool, v *types.Var, val any, ok bool) {
						r.calls++
						if !ok {
							if v != nil || val != nil {
								t.Fatal(v, val)
							}
							r.empty = true
						} else if v.Name() == variable && !addr {
							if !strings.Contains(owner, entry) || variable == "n" && val != input {
								t.Fatal(owner, v, val)
							}
							r.typ = reflect.TypeOf(val)
						}
					}
					c.SetDebug(func(d *ixgo.DebugInfo) {
						v, val, ok := d.AsVar()
						check(&want, d.FunctionName(), d.IsAddr, v, val, ok)
					})
					i.SetDebug(func(d x.DebugInfo) {
						v, val, ok := compiler.AsVar(&d)
						check(&got, d.FunctionName(), d.IsAddr, v, val, ok)
					})
					a, ea := ref.RunFunc(entry, input)
					b, eb := invoke(f, budget, x.Int(input))
					if (ea != nil) != (eb != nil) || ea == nil && !reflect.DeepEqual(a, b.Interface()) {
						t.Fatal(a, ea, b, eb)
					}
					if before != old || got.typ == nil || got.typ != want.typ || variable == "f" && got.typ.Kind() != reflect.Func || entry == "Root" && (!got.empty || !want.empty) {
						t.Fatalf("%s budget=%d got %+v want %+v", entry, budget, got, want)
					}
					if filter && (emitted != 0 || filtered == 0) {
						t.Fatal(emitted, filtered)
					}
					calls := got.calls + want.calls
					i.SetDebug(nil)
					c.SetDebug(nil)
					ref.RunFunc(entry, input)
					invoke(f, budget, x.Int(input))
					if got.calls+want.calls != calls {
						t.Fatal("disabled callback fired")
					}
				}
			}
		})
	}
}
