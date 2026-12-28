package upstream

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/goplus/ixgo/testdata/direct_call/host"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Compare the actual selector counts in addition to the script results.
// Unbound selectors, go and defer execute host.go in the candidate.
var methodCases = map[string][4]int32{
	"TestStaticMethodCallUsesDirectCall":           {1, 0, 0, 0},
	"TestInvokeUsesDirectCallsAndReflectFallback":  {1, 1, 1, 0},
	"TestInvokeUsesRegisteredSelector":             {1, 0, 0, 0},
	"TestDirectCallGoAndInvokeDeferUseRegularPath": {},
	"TestDescriptionInvokeDirectAdapters":          {6, 0, 0, 0},
}

func init() {
	ixgo.RegisterPackage(&ixgo.Package{Name: "host", Path: methodPkg, NamedTypes: map[string]reflect.Type{
		"Counter": reflect.TypeFor[host.Counter](), "FallbackCounter": reflect.TypeFor[host.FallbackCounter](),
		"ValueCounter": reflect.TypeFor[host.ValueCounter](), "Recorder": reflect.TypeFor[host.Recorder](),
	}})
}

const methodPkg = "github.com/goplus/ixgo/testdata/direct_call/host"

type methodTrace struct{ pointer, value, valuePtr, record atomic.Int32 }

func (n *methodTrace) adapters(override bool) map[string]ixgo.DirectCallAdapter {
	return map[string]ixgo.DirectCallAdapter{
		"(*Counter).Value": func(c ixgo.DirectCallContext) {
			n.pointer.Add(1)
			if override {
				c.SetResult(-1)
				return
			}
			c.SetResult(ixgo.DirectCallArg[*host.Counter](c, 0).Value())
		},
		"ValueCounter.Value": func(c ixgo.DirectCallContext) {
			n.value.Add(1)
			c.SetResult(ixgo.DirectCallArg[host.ValueCounter](c, 0).Value())
		},
		"(*ValueCounter).Value": func(c ixgo.DirectCallContext) {
			n.valuePtr.Add(1)
			c.SetResult(ixgo.DirectCallArg[*host.ValueCounter](c, 0).Value())
		},
		"(*Recorder).Record": func(c ixgo.DirectCallContext) {
			n.record.Add(1)
			ixgo.DirectCallArg[*host.Recorder](c, 0).Record(ixgo.DirectCallArg[int](c, 1))
		},
	}
}

func (n *methodTrace) bind(override bool, hosts ixgo2.Bindings) error {
	data, err := os.ReadFile(filepath.Join(os.Getenv("IXGO_TEST_ROOT"), "testdata/direct_call/host/host.go"))
	if err != nil {
		return err
	}
	hosts[methodPkg] = ixgo2.SourcePackage{"host.go": string(data)}
	hosts[methodPkg+".(*Counter).Value"] = ixgo2.DirectMethod(func(c ixgo2.MethodCall) ixgo2.Value {
		n.pointer.Add(1)
		if override {
			return ixgo2.Int(-1)
		}
		v := host.Counter(c.Receiver().Int())
		return ixgo2.Int(v.Value())
	})
	hosts[methodPkg+".ValueCounter.Value"] = ixgo2.DirectMethod(func(c ixgo2.MethodCall) ixgo2.Value {
		n.value.Add(1)
		return ixgo2.Int(host.ValueCounter(c.Receiver().Int()).Value())
	})
	hosts[methodPkg+".(*ValueCounter).Value"] = ixgo2.DirectMethod(func(c ixgo2.MethodCall) ixgo2.Value {
		n.valuePtr.Add(1)
		v := host.ValueCounter(c.Receiver().Int())
		return ixgo2.Int((&v).Value())
	})
	hosts[methodPkg+".(*Recorder).Record"] = ixgo2.DirectMethod(func(c ixgo2.MethodCall) ixgo2.Value {
		n.record.Add(1)
		r := host.Recorder{Values: c.Field(0).Interface().(chan int)}
		r.Record(c.Arg(0).Int())
		return ixgo2.Value{}
	})
	return nil
}

func overrideCounter(test string) bool {
	return test == "TestDescriptionInvokeDirectAdapters" || test == "TestInvokeUsesRegisteredSelector"
}

func (n *methodTrace) run(test string, fn func([]ixgo2.Value) (any, error)) (o outcome) {
	runs := 1
	var expected any
	if test == "TestDescriptionInvokeDirectAdapters" {
		runs, expected = 3, 16
	}
	for range runs {
		v, err := fn(nil)
		if err != nil || v != expected {
			return outcome{Stage: "fixture", Failure: fmt.Sprintf("%s: returned %v, %v, want %v", test, v, err, expected)}
		}
		o.Values = append(o.Values, typedValue(v, 1))
	}
	got := [4]int32{n.pointer.Swap(0), n.value.Swap(0), n.valuePtr.Swap(0), n.record.Swap(0)}
	if want := methodCases[test]; got != want {
		return outcome{Stage: "fixture", Failure: fmt.Sprintf("%s: selector counts %v, want %v", test, got, want)}
	}
	return o
}

func TestReplayDirectMethods(t *testing.T) {
	report := scanCorpus(t)
	seen := map[string]bool{}
	for _, s := range report.Scripts {
		if _, ok := methodCases[s.Test]; !ok {
			continue
		}
		r := replay(s, report)
		if r.Status != "match" || len(r.Calls) != 1 {
			t.Fatalf("%s: %+v", s.Test, r)
		}
		seen[s.Test] = true
		if s.Test != "TestDescriptionInvokeDirectAdapters" {
			continue
		}
		for _, mode := range []ixgo.Mode{ixgo.EnableInstructionDescriptions, ixgo.EnableInstructionExecution, ixgo.EnableInstructionDescriptions | ixgo.EnableInstructionExecution} {
			fixture := &replayFixture{methods: new(methodTrace), test: s.Test, mode: mode}
			got := probe{name: "Run", results: 1}.reference(s.Source, fixture)
			if !reflect.DeepEqual(got, r.Calls[0].Fast) {
				t.Fatalf("mode %d: %+v", mode, got)
			}
		}
	}
	if len(seen) != len(methodCases) {
		t.Fatalf("missing direct method scripts, found %v", seen)
	}
}

// The reference accepts (T).M. The candidate requires canonical keys, and
// must preserve distinct value and pointer selectors on replay.
func TestReplayDirectMethodAliases(t *testing.T) {
	const test = "TestInvokeUsesDirectCallsAndReflectFallback"
	src := symbolSource(t, "direct_call_test.go", test)
	check := func(t *testing.T, trace *methodTrace, err error) {
		t.Helper()
		o := trace.run(test, func([]ixgo2.Value) (any, error) { return nil, err })
		if o.Stage != "" {
			t.Fatal(o.Failure)
		}
	}
	original := new(methodTrace)
	adapters := original.adapters(false)
	replace := adapters["ValueCounter.Value"]
	adapters["ValueCounter.Value"] = func(ctx ixgo.DirectCallContext) { ctx.SetResult(-1) }
	ixgo.RegisterDirectCalls(methodPkg, adapters)
	ixgo.RegisterDirectCalls(methodPkg, map[string]ixgo.DirectCallAdapter{"(ValueCounter).Value": replace})
	t.Cleanup(func() { ixgo.RegisterDirectCalls(methodPkg, new(methodTrace).adapters(false)) })
	_, err := ixgo.NewContext(0).RunFile("main.go", src, nil)
	check(t, original, err)
	candidate := new(methodTrace)
	hosts := ixgo2.Bindings{}
	if err := candidate.bind(false, hosts); err != nil {
		t.Fatal(err)
	}
	for from, to := range map[string]string{
		methodPkg + ".ValueCounter.Value":    methodPkg + ".(ValueCounter).Value",
		methodPkg + ".(*ValueCounter).Value": "(*" + methodPkg + ".ValueCounter).Value",
	} {
		if _, err := ixgo2.NewHost(ixgo2.LoadOptions{}, ixgo2.Bindings{to: hosts[from]}); err == nil {
			t.Fatalf("accepted alternate direct method name %q", to)
		}
	}
	eachCallbackProgram(t, src, "", hosts, func(t *testing.T, i *ixgo2.Instance, budget int) {
		f, err := i.Bind("main")
		if err != nil {
			t.Fatal(err)
		}
		_, err = invoke(f, budget)
		check(t, candidate, err)
	})
}
