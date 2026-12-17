//go:build !go1.27

package upstream

import "testing"

// TestReplayGo127 executes these sources on newer toolchains. Until then
// require the same type-checking failure as ixgo on the original source.
func TestReplayPreGo127(t *testing.T) {
	report := scanCorpus(t)
	for _, tc := range []struct{ test, reason string }{
		{"TestPromotedFieldsInLiteral", "unknown field count in struct literal of type record"},
		{"TestGenericFunctionAssignmentInference", "cannot use generic function genericFormatter without instantiation"},
	} {
		t.Run(tc.test, func(t *testing.T) {
			inputs := scriptsFor(report, "typeparam_go127_test.go", tc.test, "main")
			if len(inputs) != 1 {
				t.Fatalf("got %d scripts, want 1", len(inputs))
			}
			checkSourceRejection(t, "main.go", inputs[0], tc.reason)
		})
	}
}
