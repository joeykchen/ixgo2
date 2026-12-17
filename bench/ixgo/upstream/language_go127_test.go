//go:build go1.27

package upstream

import "testing"

// These sources require the Go 1.27 type checker. Keep them in the
// ordinary report on older toolchains, including the compiler diagnostic.
func TestReplayGo127(t *testing.T) {
	report := scanCorpus(t)
	for _, test := range []string{"TestPromotedFieldsInLiteral", "TestGenericFunctionAssignmentInference", "TestConcreteMethods"} {
		t.Run(test, func(t *testing.T) {
			for _, s := range report.Scripts {
				if s.Path == "typeparam_go127_test.go" && s.Test == test {
					r := replay(s, report)
					if r.Status != "match" || len(r.Calls) != 1 || r.Calls[0].Name != "main" {
						t.Fatalf("%s: %+v", test, r)
					}
					return
				}
			}
			t.Fatal("missing Go 1.27 script")
		})
	}
}
