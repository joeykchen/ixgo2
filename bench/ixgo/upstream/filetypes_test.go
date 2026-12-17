package upstream

import (
	"fmt"
	"io/fs"
	"testing"
)

// These snippets have empty mains. Exercise their constructors and promoted
// methods separately. The ixgo2 script record stays inside the interpreter.
func TestReplayFileMode(t *testing.T) {
	report := scanCorpus(t)
	for _, name := range []string{"TestPromotedMethodLayoutDifferentIndices", "TestPromotedMethodLayoutIcallUsage"} {
		t.Run(name, func(t *testing.T) {
			run, f := argumentProbe(t, report, "interp_test.go", name, "New",
				`func Check() string{return New().(interface{String()string}).String()}`)
			ref := run()
			want := fs.FileMode(11).String()
			if s, ok := ref.(fmt.Stringer); !ok || s.String() != want {
				t.Fatalf("ixgo New() = %T %v", ref, ref)
			}
			for _, budget := range []int{limit, 1} {
				got, err := invoke(f, budget)
				if err != nil || got.Text() != want {
					t.Fatalf("ixgo2 budget %d: %v %v", budget, got.Interface(), err)
				}
			}
		})
	}
}
