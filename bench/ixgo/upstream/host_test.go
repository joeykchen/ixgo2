package upstream

import (
	"slices"
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Check host call traces in addition to the normal replay of the same scripts.
func TestReplayHost(t *testing.T) {
	report := scanCorpus(t)
	type event struct{ x, y, result int }
	cases := []struct {
		file, test string
		want       []event
	}{
		{"interp_test.go", "TestOpAlloc", nil},
		{"interp_test.go", "TestRegisterExternal", []event{{10, 20, 200}}},
		{"direct_call_test.go", "TestStaticPackageCallUsesDirectCall", []event{{20, 22, 42}}},
		{"direct_call_test.go", "TestContextOverrideSkipsStaticDirectCall", []event{{20, 22, 43}}},
		{"direct_call_test.go", "TestStaticDirectCallUsesRegisteredSelector", []event{{20, 22, -1}}},
	}
	for _, tc := range cases {
		t.Run(tc.test, func(t *testing.T) {
			sources := scriptsFor(report, tc.file, tc.test, "main")
			if len(sources) != 1 {
				t.Fatalf("got %d main scripts, want 1", len(sources))
			}
			src := sources[0]
			ctx := ixgo.NewContext(0)
			var trace []event
			op := directOps[tc.test]
			external := tc.test == "TestRegisterExternal"
			if external {
				op = func(x, y int) int { return x * y }
			}
			host := func(x, y int) int {
				n := op(x, y)
				trace = append(trace, event{x, y, n})
				return n
			}
			check := func(engine string, err error) {
				t.Helper()
				if err != nil || !slices.Equal(trace, tc.want) {
					t.Fatalf("%s: err=%v calls=%v, want success and %v", engine, err, trace, tc.want)
				}
				trace = nil
			}
			hosts := ixgo2.Bindings{}
			if external {
				v := 200
				ctx.RegisterExternal("main.call", host)
				ctx.RegisterExternal("main.v", &v)
				hosts["call"] = host
			} else if tc.file == "direct_call_test.go" {
				defer installDirect(ctx, tc.test, host)()
				hosts[directKey] = host
			}
			_, err := ctx.RunFile("main.go", src, nil)
			check("ixgo", err)
			p, err := compiler.Compile("main.go", src, hosts)
			if err != nil {
				t.Fatal(err)
			}
			check("ixgo2", runHosted(t, p, limit, external))
			check("ixgo2 single step", runHosted(t, p, 1, external))
			if !external {
				return
			}

			// Removing the override restores the script's addition. ixgo2
			// binds at compile time and prefixes panics with a source location.
			ctx.RegisterExternal("main.call", nil)
			_, ref := ctx.RunFile("main.go", src, nil)
			plain, err := compiler.Compile("main.go", src, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := runHosted(t, plain, 1, true)
			if ref == nil || ref.Error() != "30" || got == nil || !strings.HasSuffix(got.Error(), " in main: "+ref.Error()) || len(trace) != 0 {
				t.Fatalf("without override: ixgo=%v ixgo2=%v calls=%v", ref, got, trace)
			}
		})
	}
}

func runHosted(t *testing.T, p *ixgo2.Program, budget int, external bool) error {
	t.Helper()
	i, err := p.NewWithConfig(ixgo2.InstanceConfig{InitBudget: limit})
	if err != nil {
		t.Fatal(err)
	}
	if external {
		if err = i.SetGlobal("v", ixgo2.Int(200)); err != nil {
			t.Fatal(err)
		}
	}
	f, err := i.Bind("main")
	if err != nil {
		t.Fatal(err)
	}
	_, err = invoke(f, budget)
	return err
}
