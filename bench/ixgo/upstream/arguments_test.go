package upstream

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func loadReference(t *testing.T, src string) *ixgo.Interp {
	t.Helper()
	return loadContext(t, ixgo.NewContext(ixgo.SupportMultipleInterp), src)
}
func loadContext(t testing.TB, ctx *ixgo.Context, src string) *ixgo.Interp {
	t.Helper()
	ref, err := ctx.LoadInterp("main.go", src)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ref.UnsafeRelease)
	if err = ref.RunInit(); err != nil {
		t.Fatal(err)
	}
	return ref
}

// Supplement the direct host inputs in ordinary replay with script-created
// arguments. The extra source file leaves the original script unchanged.
func argumentProbe(t *testing.T, report *corpus.Report, file, test, name, bridge string) (func(...any) any, *ixgo2.Func) {
	t.Helper()
	sources := scriptsFor(report, file, test, "main")
	if len(sources) != 1 {
		t.Fatalf("%s: expected one main script, got %d", test, len(sources))
	}
	src := sources[0]
	ref := loadReference(t, src)
	run := func(args ...any) any {
		t.Helper()
		v, err := ref.RunFunc(name, args...)
		if err != nil {
			t.Fatalf("ixgo %s: %v", name, err)
		}
		return v
	}
	p, err := compiler.CompileFiles(map[string]string{"main.go": src, "argument.go": "package main\n" + bridge}, nil)
	if err != nil {
		t.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	f, err := i.Bind("Check")
	if err != nil {
		t.Fatal(err)
	}
	return run, f
}

// Each execution needs a fresh argument because receive consumes a value.
func checkArgument(t *testing.T, f *ixgo2.Func, want any, input func() ixgo2.Value) {
	t.Helper()
	for _, budget := range []int{limit, 1} {
		got, err := invoke(f, budget, input())
		if err != nil || !reflect.DeepEqual(got.Interface(), want) {
			t.Fatalf("budget %d: got %#v, %v, want %#v", budget, got.Interface(), err, want)
		}
	}
}

func TestReplayArguments(t *testing.T) {
	report := scanCorpus(t)
	t.Run("Reader", func(t *testing.T) {
		// Compare the original Read(strings.NewReader(s)) with the buffer
		// supported by both interpreters. The source checks counts 2, 1,
		// then 0 with io.EOF. Private adapter counters are outside the probe.
		ref, f := argumentProbe(t, report, "execution_test.go", "TestExternalInvokeAdapterMultiResults", "Read", `
			import ("bytes";"strings")
			func Check(s string) string {
				got := Read(strings.NewReader(s))
				if Read(bytes.NewBufferString(s))!=got{panic("buffer disagrees with reader")}
				return got
			}
		`)
		for _, s := range []string{"abc", "界", "\x00\xffb"} {
			want := ref(strings.NewReader(s))
			if got := ref(bytes.NewBufferString(s)); got != want || want != s {
				t.Fatalf("ixgo Read(%q): reader=%q buffer=%q", s, want, got)
			}
			checkArgument(t, f, want, func() ixgo2.Value { return ixgo2.String(s) })
		}
	})

	// Compare callback traces independently of the debugger's position
	// tracking and concurrent worker bookkeeping.
	for _, tc := range []struct {
		test, name string
		inputs     []int
	}{
		{"TestExecutionTrackerGoroutinesOnSameLine", "Worker", []int{0, 1}},
		{"TestExecutionStackSameLineRecursion", "Root", []int{3, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref, f := argumentProbe(t, report, "execution_test.go", tc.test, tc.name, `
				func Check(n int) []int {
					var trace []int
					`+tc.name+`(n, func(v int) { trace = append(trace, v) })
					return trace
				}
			`)
			for _, n := range tc.inputs {
				var want []int
				ref(n, func(v int) { want = append(want, v) })
				if len(want) == 0 {
					t.Fatalf("ixgo %s(%d) made no callbacks", tc.name, n)
				}
				checkArgument(t, f, want, func() ixgo2.Value { return ixgo2.Int(n) })
			}
		})
	}

	t.Run("Channel", func(t *testing.T) {
		ref, f := argumentProbe(t, report, "interp_memo_test.go", "TestGCGlobalChannelReceive", "receive",
			`func Check(v any) int { return receive(v.(chan int)) }`)
		for _, closed := range []bool{false, true} {
			channel := func() chan int {
				ch := make(chan int, 1)
				if closed {
					close(ch)
				} else {
					ch <- 42
				}
				return ch
			}
			checkArgument(t, f, ref(channel()), func() ixgo2.Value { return ixgo2.Any(channel()) })
		}
	})
}
