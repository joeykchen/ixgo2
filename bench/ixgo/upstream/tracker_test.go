package upstream

import (
	"go/token"
	"slices"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func trackedProgram(t *testing.T, src string, h x.Bindings, tr *x.ExecutionTracker) *x.Program {
	t.Helper()
	p, err := (compiler.Options{ExecutionTracker: tr}).CompileFiles(map[string]string{"execution.go": src}, h)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func trackedInstance(t *testing.T, src string, h x.Bindings, tr *x.ExecutionTracker) *x.Instance {
	t.Helper()
	i, err := trackedProgram(t, src, h, tr).New()
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func trackedFunction(t *testing.T, src, entry string, h x.Bindings, tr *x.ExecutionTracker) *x.Func {
	t.Helper()
	f, err := trackedInstance(t, src, h, tr).Bind(entry)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestReplayTrackedPositions(t *testing.T) {
	report := scanCorpus(t)
	for _, tc := range []struct {
		test, name      string
		arg, want, runs int
		lines           []int
	}{
		{"NestedPositions", "Root", 40, 42, 1, []int{4, 5, 2, 5, 6, 0}},
		{"RecursiveLineAndFrameReuse", "Recurse", 10, 0, 8, []int{2, 0}},
		{"RepeatedPositions", "Root", 4, -1, 1, []int{2, 0}},
	} {
		t.Run(tc.test, func(t *testing.T) {
			srcs := scriptsFor(report, "execution_test.go", "TestExecutionTracker"+tc.test, "main")
			expected := 1
			if tc.test == "RepeatedPositions" {
				expected = 2
			}
			if len(srcs) != expected {
				t.Fatalf("found %d sources, want %d", len(srcs), expected)
			}
			for _, src := range srcs {
				var lines []int
				ref := ixgo.NewContext(ixgo.EnableCachedReg)
				ref.SetLeastCallForEnablePool(0)
				rt := ixgo.NewExecutionTracker(func(e ixgo.ExecutionPosition) { lines = append(lines, e.Position.Line) })
				defer rt.Close()
				ref.SetExecutionTracker(rt)
				r, err := ref.LoadInterp("execution.go", src)
				if err != nil {
					t.Fatal(err)
				}
				defer r.UnsafeRelease()
				var got []int
				var seq, id uint64
				tracker := x.NewExecutionTracker(func(e x.ExecutionPosition) {
					if e.Sequence <= seq || e.GoroutineID == 0 || id != 0 && id != e.GoroutineID {
						t.Fatalf("bad sequence: %+v", e)
					}
					id, seq = e.GoroutineID, e.Sequence
					if e.Clear {
						id = 0
						if e.Position != (token.Position{}) {
							t.Fatal(e)
						}
					} else if e.Position.Filename != "execution.go" {
						t.Fatal(e)
					}
					got = append(got, e.Position.Line)
				})
				defer tracker.Close()
				f := trackedFunction(t, src, tc.name, nil, tracker)
				for _, budget := range []int{limit, 1} {
					for range tc.runs {
						got, lines = nil, nil
						want, err := r.RunFunc(tc.name, tc.arg)
						if err != nil || tc.want >= 0 && want != tc.want || !slices.Equal(lines, tc.lines) {
							t.Fatalf("ixgo got %v %v %v", want, err, lines)
						}
						v, err := invoke(f, budget, x.Int(tc.arg))
						if err != nil || v.Interface() != want || !slices.Equal(got, lines) {
							t.Fatalf("budget=%d value=%v err=%v, lines=%v want %v", budget, v, err, got, lines)
						}
					}
				}
			}
		})
	}
}

func TestReplayTrackedMultiResult(t *testing.T) {
	src := mainScript(t, scanCorpus(t), "execution_test.go", "TestExecutionTrackerGCAndMultiResultFrameReuse").Source
	for _, budget := range []int{limit, 1} {
		var got []int
		tr := x.NewExecutionTracker(func(e x.ExecutionPosition) { got = append(got, e.Position.Line) })
		f := trackedFunction(t, src, "Root", nil, tr)
		for n := range 4 {
			got = nil
			v, err := invoke(f, budget, x.Int(n))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(v.Results(), []x.Value{x.Int(n*6 + 9), x.Int(n)}) {
				t.Fatal(v.Results())
			}
			returns := 0
			for j, line := range got {
				if line == 3 {
					if j+1 >= len(got) || got[j+1] != 8 {
						t.Fatalf("lost caller %v", got)
					}
					returns++
				}
			}
			if returns != 3 || got[len(got)-1] != 0 {
				t.Fatalf("invalid trace %v", got)
			}
		}
		tr.Close()
	}
}
