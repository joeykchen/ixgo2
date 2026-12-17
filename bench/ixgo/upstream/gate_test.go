package upstream

import (
	_ "embed"
	"fmt"
	"os"
	"strings"
	"testing"
)

const minTemplates = 593

// A previously runnable script must not silently disappear, lose an entry
// point or turn into a compilation failure when the frontend changes.
//
//go:embed testdata/required.txt
var required string

func (out summary) checkCoverage(t *testing.T) {
	t.Helper()
	if suite := os.Getenv("IXGO_SUITE"); suite != "" {
		for _, failure := range verifyBaseline(out.Rows, suite, required) {
			t.Error(failure)
		}
	}
}

func verifyBaseline(rows []row, suite, manifest string) []string {
	var failures []string
	byID := make(map[string]row, len(rows))
	templates := 0
	for _, r := range rows {
		if _, ok := byID[r.ID]; ok {
			failures = append(failures, fmt.Sprintf("duplicate script %s", r.ID))
		}
		byID[r.ID] = r
		if r.Template {
			templates++
			if r.Status != "match" {
				failures = append(failures, fmt.Sprintf("expression template %s: %s", r.ID, r.Status))
			}
		}
	}
	if templates < minTemplates {
		failures = append(failures, fmt.Sprintf("expression matrix shrank to %d cases", templates))
	}
	seen := map[string]bool{}
	for line := range strings.Lines(manifest) {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] == "#" {
			continue
		}
		if len(f) != 4 || (f[0] != "both" && f[0] != "local" && f[0] != "pin") {
			failures = append(failures, "invalid baseline line: "+line)
			continue
		}
		if f[0] != "both" && f[0] != suite {
			continue
		}
		if seen[f[1]] {
			failures = append(failures, "duplicate baseline script "+f[1])
			continue
		}
		seen[f[1]] = true
		r, ok := byID[f[1]]
		if !ok {
			failures = append(failures, fmt.Sprintf("%s %s: missing script", f[3], f[1]))
			continue
		}
		if r.Status == "unsupported" {
			failures = append(failures, fmt.Sprintf("%s %s: lost bytecode support: %s", f[3], r.ID, r.Diagnostic))
			continue
		}
		failures = append(failures, r.verifyEntries(f[2], f[3])...)
	}
	return failures
}

func (r row) verifyEntries(entries, source string) []string {
	var failures []string
	// A case without a verified entry still locks in successful
	// compilation. Later matches can strengthen this requirement.
	if entries == "-" {
		if r.Status == "rejected" || r.Status == "crash" || r.Status == "" {
			failures = append(failures, fmt.Sprintf("%s %s: lost compilation (%s %s)", source, r.ID, r.Status, r.Diagnostic))
		}
		return failures
	}
	got := make(map[string]string, len(r.Calls))
	for _, c := range r.Calls {
		if _, ok := got[c.Name]; ok {
			failures = append(failures, fmt.Sprintf("duplicate entry %s %s", r.ID, c.Name))
		}
		got[c.Name] = c.Status
	}
	names := map[string]bool{}
	for entry := range strings.SplitSeq(entries, ",") {
		name, panics := strings.CutPrefix(entry, "!")
		want := "match"
		if panics {
			want = "panic_match"
		} else if status, operand, ok := strings.Cut(entry, ":"); ok && (status == "budget" || status == "blocked") {
			want, name = status, operand
		}
		if name == "" || name == "-" || strings.HasPrefix(name, "!") || strings.Contains(name, ":") || names[name] {
			failures = append(failures, "invalid or duplicate baseline entry "+entry)
			continue
		}
		names[name] = true
		if got[name] != want {
			failures = append(failures, fmt.Sprintf("%s %s %s: want %s, got %q (%s %s)", source, r.ID, name, want, got[name], r.Status, r.Diagnostic))
		}
	}
	return failures
}

func baselineTemplates() []row {
	rows := make([]row, minTemplates)
	for i := range rows {
		rows[i] = row{ID: fmt.Sprint(i), Template: true, Status: "match"}
	}
	return rows
}

func TestBaselineRejectsRegressions(t *testing.T) {
	const manifest = "both id f,!g example\nlocal extra other test"
	rows := baselineTemplates()
	good := row{ID: "id", Calls: []call{{Name: "f", Status: "match"}, {Name: "g", Status: "panic_match"}}}
	for _, tc := range []struct {
		r    row
		want int
	}{
		{good, 0}, {row{}, 1}, {row{ID: "id", Status: "rejected"}, 2},
		{row{ID: "id", Calls: good.Calls[:1]}, 1},
		{row{ID: "id", Calls: []call{{Name: "f", Status: "budget"}, {Name: "g", Status: "match"}}}, 2},
	} {
		if got := verifyBaseline(append(rows, tc.r), "pin", manifest); len(got) != tc.want {
			t.Errorf("%+v: %v", tc.r, got)
		}
	}
	for _, status := range []string{"compiled", "blocked", "budget", "reference_error", "match", "panic_match", "rejected", "crash"} {
		got := verifyBaseline(append(rows, row{ID: "id", Status: status}), "local", "both id - example")
		if (len(got) != 0) != (status == "rejected" || status == "crash") {
			t.Fatalf("compile-only baseline: %s: %v", status, got)
		}
	}
	rows[0].Status = "rejected"
	if got := verifyBaseline(append(rows, good), "local", manifest); len(got) != 2 {
		t.Fatal(got)
	}
}

// Duplicate names must not let a later successful call hide a failure.
func TestBaselineRejectsDuplicateKeys(t *testing.T) {
	const manifest = "both id run sample"
	rows := baselineTemplates()
	good := row{ID: "id", Calls: []call{{Name: "run", Status: "match"}}}
	dup := row{ID: "id", Calls: []call{{Name: "run", Status: "budget"}, {Name: "run", Status: "match"}}}
	for _, inputs := range [][]row{{good, good}, {dup}} {
		if got := verifyBaseline(append(rows, inputs...), "local", manifest); len(got) != 1 || !strings.Contains(got[0], "duplicate") {
			t.Fatalf("duplicate accepted: %v", got)
		}
	}
}

func TestBaselineRejectsAmbiguousManifest(t *testing.T) {
	rows := append(baselineTemplates(), row{ID: "id", Status: "match", Calls: []call{{Name: "Run", Status: "match"}}})
	for _, entries := range []string{"Run,Run", "Run,!Run", "Run,", "Run,,Run", "Run,!", "Run,-", "Run,!!Run", "Run,blocked:Run", "budget:!Run", "unknown:Run", "blocked:", "blocked:budget:Run", "Run example\nboth id -"} {
		if got := verifyBaseline(rows, "local", "local id "+entries+" example"); len(got) == 0 || !strings.Contains(got[0], "baseline") {
			t.Errorf("%q accepted or masked: %v", entries, got)
		}
	}
	if got := verifyBaseline(rows, "local", "pin id - example\nlocal id Run example"); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestBaselineSuspensions(t *testing.T) {
	r := row{ID: "id", Calls: []call{{Name: "wait", Status: "blocked"}, {Name: "spin", Status: "budget"}}}
	if failures := r.verifyEntries("blocked:wait,budget:spin", "test"); len(failures) != 0 {
		t.Fatal(failures)
	}
	for _, entries := range []string{"wait,spin", "budget:wait,blocked:spin", "blocked:other,budget:other2"} {
		if failures := r.verifyEntries(entries, "test"); len(failures) != 2 {
			t.Fatal(entries, failures)
		}
	}
}

func TestBaselineReloadRequirements(t *testing.T) {
	for _, entries := range []string{"Run", "-"} {
		line := "both id " + entries + " test"
		rows := append(baselineTemplates(), row{ID: "id", Status: "unsupported"})
		if len(verifyBaseline(rows, "local", line)) == 0 {
			t.Fatal("lost bytecode accepted", line)
		}
		rows[len(rows)-1] = row{ID: "id", Status: "match", Calls: []call{{Name: "Run", Status: "match"}}}
		if len(verifyBaseline(rows, "local", line+" source-only")) == 0 {
			t.Fatal("obsolete exemption accepted", line)
		}
	}
}
