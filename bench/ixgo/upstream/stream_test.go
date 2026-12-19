package upstream

import (
	"strings"
	"testing"

	"github.com/goplus/ixgo"
	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

type countedReader struct {
	*strings.Reader
	calls int
}

func (r *countedReader) Read(b []byte) (int, error) { r.calls++; return r.Reader.Read(b) }

func TestReplayExternalReader(t *testing.T) {
	data := scanCorpus(t)
	s := mainScript(t, data, "execution_test.go", "TestExternalInvokeAdapterMultiResults")
	r := replay(s, data)
	if r.Status != "match" || len(r.Calls) != 1 || r.Calls[0].Name != "Read" || len(r.Calls[0].Reference.Values) != 4 {
		t.Fatal(r)
	}
	p, err := compiler.Compile("external_reader.go", s.Source, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{limit, 1} {
		ref := loadContext(t, ixgo.NewContext(ixgo.DisableMemo), s.Source)
		inst, err := p.New()
		if err != nil {
			t.Fatal(err)
		}
		checkExternalReader(instructionPair{t, ref, inst, budget})
	}
}

func checkExternalReader(p instructionPair) {
	t := p.t
	t.Helper()
	f, err := p.vm.Bind("Read")
	if err != nil {
		t.Fatal(err)
	}
	a, b := new(countedReader), new(countedReader)
	for range 3 {
		a.Reader = strings.NewReader("abc")
		b.Reader = strings.NewReader("abc")
		want := p.run("Read", a)
		got, err := invoke(f, p.budget, x.Any(b))
		if err != nil || got.Interface() != want || want != "abc" {
			t.Fatal(want, got, err)
		}
	}
	if a.calls != 9 || b.calls != 9 {
		t.Fatal(a.calls, b.calls)
	}
}
