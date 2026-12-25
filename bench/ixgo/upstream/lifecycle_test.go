package upstream

import (
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// TestExecutionTrackerCloseCannotBeReopened resets the same interpreter,
// including functions retained before Abort. No new session is created.
func TestReplayTrackerRestart(t *testing.T) {
	src := mainScript(t, scanCorpus(t), "execution_test.go", "executionTestSource").Source
	for _, loaded := range []bool{false, true} {
		var refEvents, events int
		tracker := ixgo.NewExecutionTracker(func(ixgo.ExecutionPosition) { refEvents++ })
		tr := x.NewExecutionTracker(func(x.ExecutionPosition) { events++ })
		ctx := ixgo.NewContext(ixgo.SupportMultipleInterp)
		ctx.SetExecutionTracker(tracker)
		ref := loadContext(t, ctx, src)
		i := receiverInstance(t, src, compiler.Options{ExecutionTracker: tr}, loaded)
		f, err := i.Bind("Root")
		if err != nil {
			t.Fatal(err)
		}
		native, ok := ref.GetFunc("Root")
		if !ok {
			t.Fatal("missing Root")
		}
		root := goFunc(t, f).(func(int) int)
		check := func(n, want int) {
			t.Helper()
			if a, b := native.(func(int) int)(n), root(n); a != want || b != a {
				t.Fatal(a, b, want)
			}
		}
		check(1, 2)
		tracker.Close()
		tr.Close()
		ref.Abort()
		i.Abort()
		check(3, 0)
		if err := ref.RunInit(); err != nil {
			t.Fatal(err)
		}
		if err := i.RunInit(); err != nil {
			t.Fatal(err)
		}
		check(41, 42)
		if events != 2 || refEvents != events {
			t.Fatal(loaded, refEvents, events)
		}
	}
}

// TestInterpPublicAPI obtains a live address before initialization. It
// must still denote the initialized variable after a later restart.
func TestReplayInitStorage(t *testing.T) {
	src := mainScript(t, scanCorpus(t), "context_test.go", "TestInterpPublicAPI").Source
	opts := compiler.Options{ExposeMethods: true}
	p, err := opts.CompileFiles(map[string]string{"main.go": src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []*x.Program{p, reloadProgram(t, p, opts)} {
		ctx := ixgo.NewContext(ixgo.SupportMultipleInterp)
		ref, err := ctx.LoadInterp("main.go", src)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(ref.UnsafeRelease)
		i, err := p.Instantiate(x.InstanceConfig{})
		if err != nil {
			t.Fatal(err)
		}
		a, ok := ref.GetVarAddr("V")
		if !ok {
			t.Fatal("missing V")
		}
		b, ok := i.GlobalAddr("V")
		if !ok {
			t.Fatal("missing V")
		}
		if *a.(*int) != 0 || *b.(*int) != 0 {
			t.Fatal("premature initialization")
		}
		for _, want := range []int{2, 42, 42} {
			if err := ref.RunInit(); err != nil {
				t.Fatal(err)
			}
			if err := i.RunInit(); err != nil {
				t.Fatal(err)
			}
			if *a.(*int) != want || *b.(*int) != want {
				t.Fatal(*a.(*int), *b.(*int), want)
			}
			*a.(*int), *b.(*int) = 42, 42
			ref.Abort()
			i.Abort()
		}
	}
}

func TestReplayProgramEntry(t *testing.T) {
	corpus := scanCorpus(t)
	scripts := scriptsFor(corpus, "execution_test.go", "TestExecutionTrackerUnwindingAndOtherHooks", "main")
	if len(scripts) != 5 {
		t.Fatal(len(scripts))
	}
	scripts = append(scripts, mainScript(t, corpus, "interp_test.go", "TestOsExit").Source,
		mainScript(t, corpus, "context_test.go", "TestInterpPublicAPI").Source)
	for j, src := range scripts {
		for _, loaded := range []bool{false, true} {
			ref := loadReference(t, src)
			inst := receiverInstance(t, src, compiler.Options{}, loaded)
			check := func() {
				t.Helper()
				want, problem := ref.RunMain()
				got, err := inst.RunMain()
				if got != want || (problem != nil) != (err != nil) || inst.ExitCode() != ref.ExitCode() {
					t.Fatalf("case %d loaded=%v: got (%d,%v) exit %d, want (%d,%v) exit %d", j, loaded, got, err, inst.ExitCode(), want, problem, ref.ExitCode())
				}
			}
			check()
			check()
			ref.Abort()
			inst.Abort()
			check()
			if err := ref.RunInit(); err != nil {
				t.Fatal(err)
			}
			if err := inst.RunInit(); err != nil {
				t.Fatal(err)
			}
			check()
		}
	}
}
