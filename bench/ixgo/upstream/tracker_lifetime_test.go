package upstream

import (
	"slices"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// Releasing one handle or creating another instance must not close the
// captured tracker. A closed tracker must never suppress independent hooks.
func TestReplayTrackerLifetime(t *testing.T) {
	src := mainScript(t, scanCorpus(t), "execution_test.go", "executionTestSource").Source
	var original, replacement []x.ExecutionPosition
	a := x.NewExecutionTracker(func(e x.ExecutionPosition) { original = append(original, e) })
	b := x.NewExecutionTracker(func(e x.ExecutionPosition) { replacement = append(replacement, e) })
	defer a.Close()
	defer b.Close()
	opt := compiler.Options{ExecutionTracker: a}
	files := map[string]string{"execution.go": src}
	compile := func() *x.Program {
		t.Helper()
		p, err := opt.CompileFiles(files, nil)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := compile()
	opt.ExecutionTracker = b
	run := func(prog *x.Program) {
		i, err := prog.New()
		if err != nil {
			t.Fatal(err)
		}
		var hooks []string
		debug := 0
		i.SetFuncHook(func(d x.DebugInfo) { hooks = append(hooks, "+"+d.Function) }, func(d x.DebugInfo) { hooks = append(hooks, "-"+d.Function) })
		i.SetDebug(func(x.DebugInfo) { debug++ })
		f, err := i.Bind("Root")
		if err != nil {
			t.Fatal(err)
		}
		if v, err := invoke(f, 1, x.Int(41)); err != nil || v.Int() != 42 {
			t.Fatal(v, err)
		}
		if err := f.Release(); err != nil {
			t.Fatal(err)
		}
		if debug == 0 || !slices.Equal(hooks, []string{"+Root", "-Root"}) {
			t.Fatal(hooks, debug)
		}
	}
	run(p)
	run(p)
	if len(original) != 4 || len(replacement) != 0 || original[2].Sequence <= original[1].Sequence {
		t.Fatal(original, replacement)
	}
	a.Close()
	run(p)
	if len(original) != 4 {
		t.Fatal(original)
	}
	run(compile())
	if len(replacement) != 2 || replacement[0].Position.Line != 2 || !replacement[1].Clear {
		t.Fatal(replacement)
	}
	opt.ExecutionTracker = nil
	run(compile())
	if len(replacement) != 2 || len(original) != 4 {
		t.Fatal(original, replacement)
	}
}
