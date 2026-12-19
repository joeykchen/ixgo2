package upstream

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/bench/ixgo/internal/corpus"
)

// A missing or changed expansion should remain visible even when the raw
// header still parses. Lock both the source hashes and the entry points.
func TestAssembledInputs(t *testing.T) {
	expected := map[string]struct {
		hashes  map[string]string
		entries string
	}{
		"4cf6926a46aec74ecfc9": {map[string]string{"count=1": "243c907340804db4c35e", "count=100": "3937cd60ee518896b61e"}, "main[count=1],main[count=100]"},
		"3f45bf38c4f53bc2a8b3": {map[string]string{"assembled": "25e219d81953d53d38c7"}, "phi[assembled],closure[assembled],interfaceCall[assembled],deferred[assembled],recovered[assembled],goroutine[assembled],gcPhi[assembled]"},
	}
	report := scanCorpus(t)
	for _, s := range report.Scripts {
		id := scriptID(s.Source)
		want, ok := expected[id]
		if !ok {
			continue
		}
		r := replay(s, report)
		if r.Raw == nil || r.Raw.ID != id || r.Raw.Status != "rejected" || r.Raw.Diagnostic == "" || !maps.Equal(r.Assembled, want.hashes) {
			t.Errorf("%s: raw=%+v expansions=%v", id, r.Raw, r.Assembled)
		}
		var names []string
		for _, c := range r.Calls {
			names = append(names, c.Name)
			if c.Status != "match" {
				t.Errorf("%s: %+v", id, c)
			}
		}
		if r.Status != "match" || strings.Join(names, ",") != want.entries {
			t.Errorf("%s: %s %s entries=%v", id, r.Status, r.Diagnostic, names)
		}
		delete(expected, id)
	}
	if len(expected) != 0 {
		t.Fatalf("missing upstream fragments %v", expected)
	}
}

// The original builder produces declarations only. Keep the exact bytes
// and run the probe as a second file on both interpreters.
type loadBenchmark struct {
	file, name string
	sizes      []int
	probe      func(int) string
}

func (b loadBenchmark) inputs(t testing.TB, run func(int, string)) {
	t.Helper()
	loadInputs(t, b.file, b.name, b.sizes, run)
}

func loadProbes(t testing.TB, s *corpus.Script) map[string]companion {
	if t == nil {
		return nil
	}
	for _, b := range []loadBenchmark{layoutLoad, receiverLoad} {
		if b.file != s.Path || b.name != s.Test {
			continue
		}
		hosts := make(map[string]companion, len(b.sizes))
		b.inputs(t, func(n int, src string) {
			if !strings.HasPrefix(src, s.Source) {
				t.Fatalf("%s: source header changed", s.Test)
			}
			label := fmt.Sprintf("count=%d", n)
			s.Assembly = append(s.Assembly, corpus.Instance{Base: label, Source: src})
			hosts[label] = companion{"main", b.probe(n)}
		})
		return hosts
	}
	return nil
}

func TestReplayLoadInputs(t *testing.T) {
	report := scanCorpus(t)
	check := func(b loadBenchmark, id string, hashes map[string]string, values map[string][]string) {
		t.Helper()
		s := mainScript(t, report, b.file, b.name)
		r := replayWith(t, s, report, nil)
		if r.Raw == nil || r.Raw.ID != id || r.Raw.Status != "compiled" || r.Raw.Diagnostic != "" || len(r.Raw.Calls) != 0 || !maps.Equal(r.Assembled, hashes) {
			t.Errorf("%s: raw=%+v expansions=%v", id, r.Raw, r.Assembled)
		}
		checkResults(t, r, values)
	}
	check(layoutLoad, "c44360d09c18e3e2c921", map[string]string{
		"count=0": "b983161b6646e35b3791", "count=1": "e8f707ddfb9750076e05", "count=100": "0f106a6f3bf420d50968",
	}, map[string][]string{
		"Probe[host][count=0]":   {"(int:-1, int:-1)"},
		"Probe[host][count=1]":   {"(int:-1, int:-1)"},
		"Probe[host][count=100]": {"(int:-1, int:-1)"},
	})
	check(receiverLoad, "1b4005600904dff19871", map[string]string{
		"count=50": "d2c8ed1f1266f284b024", "count=200": "33a9f2e778f05b3dcde7", "count=400": "92684cd3fd176c997668",
	}, map[string][]string{
		"Probe[host][count=50]":  {"int:50"},
		"Probe[host][count=200]": {"int:200"},
		"Probe[host][count=400]": {"int:400"},
	})
}
