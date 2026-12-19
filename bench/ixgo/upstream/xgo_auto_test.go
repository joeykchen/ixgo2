package upstream

import (
	"bytes"
	"errors"
	"maps"
	"strings"
	"testing"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

func TestReplayXGoAutoLambdas(t *testing.T) {
	f := readClass(t, "TestCustomAutoLambdas")
	ref, cfg := classCompiler(t, f.dep)(f.project)
	pkg, e := ref.ParseFile(f.filename, f.source)
	if e != nil {
		t.Fatal(e)
	}
	want, e := pkg.ToSource()
	if e != nil {
		t.Fatal(e)
	}
	if string(want) != f.golden {
		t.Fatalf("reference:\n%s\ngolden:\n%s", want, f.golden)
	}
	var output bytes.Buffer
	p := f.compile(t, cfg, map[string][]byte{f.filename: []byte(f.source)}, f.golden, &output)
	wantOutput := strings.Repeat("Hi\n", 10) + "x = 11\n"
	// The source ends in an intentional ForEver. Execute a fixed number
	// of instructions in one pass and single steps, then resume and cancel.
	const limit = 2048
	run := func(budget int) map[string]int {
		t.Helper()
		output.Reset()
		i, fn := classEntry(t, p)
		calls := map[string]int{}
		i.SetFuncHook(func(info ixgo2.DebugInfo) { calls[info.Function]++ }, nil)
		fn.Budget = budget
		_, err := fn.Call()
		for used := budget; used < limit && errors.Is(err, ixgo2.ErrBudget); used += budget {
			_, err = fn.Resume()
		}
		if !errors.Is(err, ixgo2.ErrBudget) || output.String() != wantOutput || calls["Step"] == 0 {
			t.Fatal(output.String(), calls, err)
		}
		for _, name := range []string{"OnStart", "RepeatUntil", "When", "ForEver"} {
			if calls[name] != 1 {
				t.Fatalf("%s entered %d times", name, calls[name])
			}
		}
		before := calls["Step"]
		fn.Budget = 128
		if _, e := fn.Resume(); !errors.Is(e, ixgo2.ErrBudget) || calls["Step"] <= before || output.String() != wantOutput {
			t.Fatal(output.String(), calls, e)
		}
		if err := fn.Cancel(); err != nil {
			t.Fatal(err)
		}
		if _, e := fn.Resume(); e == nil {
			t.Fatal("cancelled loop resumed")
		}
		return calls
	}
	if direct, stepped := run(limit), run(1); !maps.Equal(direct, stepped) {
		t.Fatal(direct, stepped)
	}
}
