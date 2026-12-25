package cli

import (
	"errors"
	"flag"
	"fmt"
	"strings"
	"testing"

	ix "github.com/joeykchen/ixgo2/runtime"
)

func TestStatus(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
		diag string
	}{
		{nil, 0, ""}, {flag.ErrHelp, 0, ""},
		{&ix.ExitError{Code: 0}, 0, ""},
		{fmt.Errorf("initialization: %w", &ix.ExitError{Code: 7}), 7, ""},
		{errors.New("bad input"), 1, "bad input\n"},
	} {
		var diag strings.Builder
		if got := Status(tc.err, &diag); got != tc.code || diag.String() != tc.diag {
			t.Fatalf("%v returned %d and %q", tc.err, got, diag.String())
		}
	}
}

func TestFlagDiagnostic(t *testing.T) {
	var diag strings.Builder
	f := NewFlags("run", "usage", &diag)
	err := f.Parse([]string{"-invalid"})
	if Status(err, &diag) != 1 || strings.Count(diag.String(), "-invalid") != 1 {
		t.Fatal(diag.String())
	}
}
