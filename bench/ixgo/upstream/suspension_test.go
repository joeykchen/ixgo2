package upstream

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

// The unbuffered receive has no sender, and the transform fixture must never
// return. Do not launch either unbounded operation in a reference goroutine.
func TestReplaySuspension(t *testing.T) {
	report := scanCorpus(t)
	for _, tc := range []struct {
		file, test, pkg, name string
		want                  error
	}{
		{"memo/check_test.go", "TestOutputAnalysisSafetyEdges", "main", "channel", x.ErrWouldBlock},
		{"transform/sccp/rewrite_test.go", "TestSCCPRewriteInfiniteLoop", "test", "target", x.ErrBudget},
	} {
		t.Run(tc.test, func(t *testing.T) {
			inputs := scriptsFor(report, tc.file, tc.test, tc.pkg)
			if len(inputs) != 1 {
				t.Fatal("fixtures", len(inputs))
			}
			i := scalarInstance(t, inputs[0], compiler.Options{})
			f, err := i.Bind(tc.name)
			if err != nil {
				t.Fatal(err)
			}
			for _, budget := range []int{1, 128} {
				f.Budget = budget
				value := 42
				var args []x.Value
				if tc.name == "channel" {
					args = []x.Value{x.Int(2), x.Pointer(&value)}
				}
				_, err = f.Call(args...)
				for steps := 0; steps < 32 && err == x.ErrBudget && tc.want != x.ErrBudget; steps++ {
					_, err = f.Resume()
				}
				if err != tc.want {
					t.Fatalf("budget=%d: %v", budget, err)
				}
				for range 3 {
					_, err = f.Resume()
					if err != tc.want || value != 42 {
						t.Fatal(err, value)
					}
				}
				if err := f.Cancel(); err != nil {
					t.Fatal(err)
				}
				if _, err := f.Resume(); err != x.ErrIdle || len(f.Stack()) != 0 || value != 42 {
					t.Fatal(err, f.Stack(), value)
				}
			}
		})
	}
}
