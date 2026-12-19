package upstream

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

type row struct {
	ID                 string
	Locations          []corpus.Location
	Testdata, Template bool
	Status, Diagnostic string
	Calls              []call
	// A complete loader input can originate from a header that parses in
	// isolation. Keep its original status, ID, and exact expansion hashes.
	Raw       *row              `json:",omitempty"`
	Assembled map[string]string `json:",omitempty"`
}

type call struct {
	Name, Status          string
	Reference, Fast, Step outcome
}

func scriptID(src string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(src)))[:20] }

func replay(s corpus.Script, report *corpus.Report) row { return replayWith(nil, s, report, nil) }

type replayLoader func(*ixgo2.Program, compiler.Options, ixgo2.Bindings) (*ixgo2.Program, error)

func replayWith(t testing.TB, s corpus.Script, report *corpus.Report, load replayLoader) (r row) {
	r.ID = scriptID(s.Source)
	r.Locations, r.Testdata, r.Template = s.Locations, s.Testdata, s.Template
	defer func() {
		if e := recover(); e != nil {
			r.Status = "crash"
			r.Diagnostic = fmt.Sprint(e)
		}
	}()
	host := companions[packageKey{s.Test, s.Package}]
	probes := loadProbes(t, &s)
	instances := s.Receivers
	if len(s.Assembly) > 0 {
		raw := r
		raw.run(s, report, "", load, host)
		r.Raw = &raw
		r.Assembled = make(map[string]string)
		instances = s.Assembly
	}
	if len(instances) == 0 {
		r.run(s, report, "", load, host)
		return
	}
	for _, instance := range instances {
		s.Source = instance.Source
		if r.Assembled != nil {
			r.Assembled[instance.Base] = scriptID(s.Source)
		}
		if probes != nil {
			host = probes[instance.Base]
		}
		r.run(s, report, "["+instance.Base+"]", load, host)
		if r.Status == "rejected" {
			r.Diagnostic = instance.Base + ": " + r.Diagnostic
			break
		}
	}
	return
}

func (r *row) run(s corpus.Script, report *corpus.Report, suffix string, load replayLoader, host companion) {
	var output bytes.Buffer
	fixture := replayFixture{out: &output, companion: host}
	bindings := ixgo2.PrintBindings(&output)
	if printAny(s.Test) {
		bindings = ixgo2.PrintAnyBindings(&output)
	}
	probes := fixture.entries(s.Source)
	fixture.argFile = bindInputs(s.Source, probes, bindings)
	probes = fixture.checkedInputs(s, probes)
	prog, err := fixture.compile(s, report, bindings)
	if err != nil {
		r.Status = "rejected"
		r.Diagnostic = err.Error()
		return
	}
	if load != nil {
		prog, err = load(prog, fixture.options, bindings)
		if err != nil {
			r.Status = "unsupported"
			r.Diagnostic = err.Error()
			return
		}
	}
	if r.Status == "" {
		r.Status = "compiled"
	}
	if len(fixture.receivers) != 0 {
		if err := r.runMethods(s.Source, prog, &fixture); err != nil {
			r.Status, r.Diagnostic = "reference_error", err.Error()
			return
		}
	}
	if fixture.test == inspectTest {
		probes = append(probes, probe{name: "Host", params: []string{"int"}, results: 1})
	}
	for _, p := range probes {
		c := call{Name: p.name + p.variant + suffix}
		c.Fast = p.candidate(prog, &output, limit, &fixture)
		c.Step = p.candidate(prog, &output, 1, &fixture)
		if !c.Fast.limited() && !c.Step.limited() {
			c.Reference = p.reference(s.Source, &fixture)
		}
		stackOutput(s.Test, &c.Fast)
		stackOutput(s.Test, &c.Step)
		stackOutput(s.Test, &c.Reference)
		r.record(fixture.test, c)
	}
}

func (r *row) record(test string, c call) {
	if !normalizeInterfacePrint(test, &c) {
		c.Status = "mismatch"
	} else {
		c.Status = classify(c)
	}
	if r.Status == "compiled" || r.Status == "match" || r.Status == "panic_match" && c.Status != "match" {
		r.Status = c.Status
	}
	r.Calls = append(r.Calls, c)
}

// The source checks the surrounding output. Require two nonzero words
// per call before omitting their process-specific values from the report.
var interfaceWords = regexp.MustCompile(`\(0x[1-9a-f][0-9a-f]*,0x[1-9a-f][0-9a-f]*\)`)

func normalizeInterfacePrint(test string, c *call) bool {
	var prefix string
	switch {
	case test == "TestBytecodeBuiltinCoverage" && c.Name == "Builtins":
		prefix = "p1q "
	case test == "TestUnsafeAndBuiltinProgram" && c.Name == "main":
		prefix = "xy 1\n"
	default:
		return true
	}
	const pair = "(<type>,<data>)"
	for _, o := range []*outcome{&c.Reference, &c.Fast, &c.Step} {
		if len(o.Values) == 0 || strings.Contains(o.Print, pair) {
			return false
		}
		o.Print = interfaceWords.ReplaceAllString(o.Print, pair)
		if o.Print != strings.Repeat(prefix+pair+"\n", len(o.Values)) {
			return false
		}
	}
	return true
}

func classify(c call) string {
	a, b := c.Fast, c.Reference
	if !slices.Equal(a.Values, c.Step.Values) || a.Stage != c.Step.Stage || a.Print != c.Step.Print || a.Failure != c.Step.Failure {
		return "resume_mismatch"
	}
	if a.limited() {
		return a.Stage
	}
	if b.Stage != "" && b.Stage != "panic" {
		return "reference_error"
	}
	if a.Print != b.Print || !slices.Equal(a.Values, b.Values) {
		return "mismatch"
	}
	if b.Failure != "" {
		if a.Stage == "panic" && a.Failure == b.Failure {
			return "panic_match"
		}
		return "mismatch"
	}
	if a.Failure != "" {
		return "execution_error"
	}
	return "match"
}

type summary struct {
	Files                    []string
	Tests                    []corpus.Location
	Counts, Testdata, Probes map[string]int
	Rows                     []row
}

// Each test process selects a single source tree. Keep only its immutable
// inventory. Copy a Script before changing it and build fresh interpreters.
var discover = sync.OnceValues(func() (*corpus.Report, error) {
	root := os.Getenv("IXGO_TEST_ROOT")
	if root == "" {
		return nil, nil
	}
	return corpus.Scan(os.DirFS(root))
})

func scanCorpus(t testing.TB) *corpus.Report {
	t.Helper()
	report, err := discover()
	if err != nil {
		t.Fatal(err)
	}
	if report == nil {
		t.Skip("use bench/align.sh to select the ixgo test tree")
	}
	return report
}

func TestCorpusSnapshot(t *testing.T) {
	first := scanCorpus(t)
	if len(first.Scripts) == 0 {
		t.Fatal("missing test scripts")
	}
	if first != scanCorpus(t) {
		t.Fatal("rescanned test tree")
	}
}

type replayBatch struct {
	Rows   []row
	Images int
}

// Wasm uses fresh processes for adjacent ranges of the same inventory.
// Keep the intermediate rows private and check the full sequence once.
func (b *replayBatch) collect(t *testing.T, load replayLoader) *summary {
	t.Helper()
	report := scanCorpus(t)
	part, total := 1, 1
	prefix := os.Getenv("IXGO_BATCH_PREFIX")
	if spec := os.Getenv("IXGO_BATCH"); spec != "" {
		_, err := fmt.Sscanf(spec, "%d/%d", &part, &total)
		if err != nil || part < 1 || part > total || total > len(report.Scripts) || prefix == "" {
			t.Fatalf("invalid replay batch %q", spec)
		}
	}
	path := func(i int) string { return fmt.Sprintf("%s.%d", prefix, i) }
	boundary := func(i int) int { return len(report.Scripts) * i / total }
	for _, s := range report.Scripts[boundary(part-1):boundary(part)] {
		b.Rows = append(b.Rows, replayWith(t, s, report, load))
	}
	if total == 1 {
		return summarize(t, report, b.Rows)
	}
	if part < total {
		writeReport(t, path(part), b)
		return nil
	}
	rows := make([]row, 0, len(report.Scripts))
	for i := 1; i < total; i++ {
		var prev replayBatch
		readReport(t, path(i), &prev)
		rows = append(rows, prev.Rows...)
		b.Images += prev.Images
	}
	return summarize(t, report, append(rows, b.Rows...))
}

func summarize(t *testing.T, report *corpus.Report, rows []row) *summary {
	t.Helper()
	out := &summary{
		Files: report.Files, Tests: report.Tests, Rows: rows,
		Counts: map[string]int{}, Testdata: map[string]int{}, Probes: map[string]int{},
	}
	if len(out.Rows) != len(report.Scripts) {
		t.Fatalf("replayed %d of %d scripts", len(out.Rows), len(report.Scripts))
	}
	for i, r := range out.Rows {
		s := report.Scripts[i]
		if want := scriptID(s.Source); r.ID != want {
			t.Fatalf("script %d: got %s, want %s", i, r.ID, want)
		}
		out.Counts[r.Status]++
		if r.Testdata {
			out.Testdata[r.Status]++
		}
		if r.Status == "crash" {
			t.Errorf("%s: %s", r.ID, r.Diagnostic)
		}
		for _, c := range r.Calls {
			out.Probes[c.Status]++
			switch c.Status {
			case "mismatch", "resume_mismatch", "execution_error":
				t.Errorf("%s:%d %s %s: %+v", s.Path, s.Line, s.Test, r.ID, c)
			case "panic_match":
				if r.Testdata {
					t.Errorf("unexpected panic in %s: %s", s.Path, c.Fast.Failure)
				}
			}
		}
	}
	t.Logf("%d files, %d tests, %d unique scripts: %v", len(out.Files), len(out.Tests), len(out.Rows), out.Counts)
	t.Logf("standalone: %v; calls: %v", out.Testdata, out.Probes)
	return out
}

func readReport(t *testing.T, path string, out any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatal(err)
	}
}

func writeReport(t *testing.T, path string, out any) {
	t.Helper()
	if path != "" {
		data, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReplay(t *testing.T) {
	out := new(replayBatch).collect(t, nil)
	if out == nil {
		return
	}
	writeReport(t, os.Getenv("IXGO_REPORT"), out)
	out.checkCoverage(t)
	if os.Getenv("IXGO_STRICT") == "1" && out.Counts["match"]+out.Counts["panic_match"] != len(out.Rows) {
		t.Error("strict mode requires a verified outcome for every discovered script")
	}
}

func TestClassify(t *testing.T) {
	base := outcome{Values: []string{"int:3"}, Print: "before\n", Stage: "panic", Failure: "boom"}
	got := base
	got.Stage = "panic"
	c := call{Reference: base, Fast: got, Step: got}
	if classify(c) != "panic_match" {
		t.Fatal(c)
	}
	for _, change := range []func(*outcome){
		func(o *outcome) { o.Failure = "other" },
		func(o *outcome) { o.Print = "changed" },
		func(o *outcome) { o.Stage = "init" },
		func(o *outcome) { o.Values = []string{"int32:3"} },
	} {
		bad := c
		change(&bad.Fast)
		if classify(bad) != "resume_mismatch" {
			t.Fatal(bad)
		}
		bad.Step = bad.Fast
		if classify(bad) != "mismatch" {
			t.Fatal(bad)
		}
	}
	type tuple []any
	if typedValue(tuple{1, 2}, 2) != typedValue([]any{1, 2}, 2) || typedValue(tuple{1, 2}, 2) == typedValue([]any{1, int32(2)}, 2) {
		t.Fatal("tuple element types")
	}
}

func TestProcessEntry(t *testing.T) {
	for src, process := range map[string]bool{
		`import p "os"; func main(){ f:=p.Exit; f(1) }`:                    true,
		`import . "runtime"; func main(){ Goexit() }`:                      true,
		`import "runtime"; func main(){ runtime.GC(); println("Goexit") }`: false,
		`import "os"; func main(){ _ = os.Stdout }`:                        false,
	} {
		got := entries("package main; " + src)
		if len(got) != 1 || got[0].runFile != process {
			t.Errorf("%s: got %v", src, got)
		}
	}
}
