package image_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func TestPublication(t *testing.T) {
	count := 0
	h := x.PublicationHost{
		Bindings:  x.Bindings{"Setup": func() { count++ }, "Next": func(i int) int { return i + 1 }},
		Contracts: map[string]string{"Next": "value-v1"}, Entries: []string{"main", "Run", "Run"},
	}
	p, err := compiler.Compile("app.go", `package main
 func init(){Setup()}
 func main(){Run()}
 func Run()int{return Next(7)}`, h.Bindings)
	if err != nil {
		t.Fatal(err)
	}
	data := ixgotest.Marshal(t, p)
	_, m, err := h.Inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.Entries, []string{"Run", "main"}) || len(m.Imports) != 2 || m.Imports[0].Name != "Next" || m.Imports[0].Contract != "value-v1" || m.Imports[0].Signature == "" || m.Imports[1].Name != "Setup" || m.ImageID == "" {
		t.Fatalf("%+v", m)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	h.Bindings["Unused"] = func() {}
	h.Contracts["Unused"] = "new"
	h.Bindings["Next"] = func(i int) int { return i + 2 }
	h.Entries = []string{"Run", "main"}
	for _, tc := range []struct {
		name   string
		change func(*x.PublicationHost, *x.Manifest)
		hint   string
	}{
		{"schema", func(_ *x.PublicationHost, m *x.Manifest) { m.Schema++ }, "schema"},
		{"format", func(_ *x.PublicationHost, m *x.Manifest) { m.Format++ }, "format"},
		{"image", func(_ *x.PublicationHost, m *x.Manifest) { m.ImageID = "" }, "image ID"},
		{"target", func(_ *x.PublicationHost, m *x.Manifest) { m.Target = "other" }, "target"},
		{"host target", func(h *x.PublicationHost, _ *x.Manifest) { h.Target = "other" }, "target"},
		{"entry", func(_ *x.PublicationHost, m *x.Manifest) { m.Entries = nil }, "entries"},
		{"missing", func(h *x.PublicationHost, _ *x.Manifest) { h.Entries = []string{"Absent"} }, "Absent"},
		{"no entries", func(h *x.PublicationHost, _ *x.Manifest) { h.Entries = nil }, "entry"},
		{"omitted", func(_ *x.PublicationHost, m *x.Manifest) { m.Imports = nil }, "Next"},
		{"extra", func(_ *x.PublicationHost, m *x.Manifest) { m.Imports = append(m.Imports, m.Imports[0]) }, "Next"},
		{"adapter", func(h *x.PublicationHost, _ *x.Manifest) { h.Contracts = map[string]string{"Next": "pointer-v2"} }, "Next"},
		{"absent policy", func(h *x.PublicationHost, _ *x.Manifest) { h.Contracts = nil }, "Next"},
		{"frame", func(h *x.PublicationHost, _ *x.Manifest) {
			h.Bindings["Next"] = x.HostFunc[func(int) int](func(f x.CallFrame) { f.SetInt(0, 1) })
		}, "manifest binding"},
		{"missing binding", func(h *x.PublicationHost, _ *x.Manifest) { delete(h.Bindings, "Setup") }, "Setup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var manifest x.Manifest
			if err := json.Unmarshal(raw, &manifest); err != nil {
				t.Fatal(err)
			}
			host := h
			host.Bindings = h.Bindings.Clone()
			tc.change(&host, &manifest)
			if p, err := host.Load(data, manifest); p != nil || err == nil || !strings.Contains(err.Error(), tc.hint) {
				t.Fatalf("program %p, error %v, want %s", p, err, tc.hint)
			}
		})
	}
	linked, err := h.Load(data, m)
	if err != nil || count != 0 {
		t.Fatal(err, count)
	}
	if got := ixgotest.Run(t, linked, "Run").Int(); got != 9 || count != 1 {
		t.Fatal(got, count)
	}
}

func TestPublicationDefaultContract(t *testing.T) {
	lookups := 0
	h := x.PublicationHost{
		Bindings: x.Bindings{"Next": func(i int) int { return i + 1 }},
		DefaultContract: func(name string) string {
			if name != "Next" {
				t.Fatalf("unexpected lookup %s", name)
			}
			lookups++
			return "native"
		},
		Entries: []string{"Run"},
	}
	p, err := compiler.Compile("run.go", `package main; func Run()int{return Next(1)}`, h.Bindings)
	if err != nil {
		t.Fatal(err)
	}
	data := ixgotest.Marshal(t, p)
	if _, err := h.Options.LoadBytecode(data, h.Bindings); err != nil || lookups != 0 {
		t.Fatal(err, lookups)
	}
	_, manifest, err := h.Inspect(data)
	if err != nil || lookups == 0 || len(manifest.Imports) != 1 || manifest.Imports[0].Contract != "native" {
		t.Fatal(err, manifest)
	}
	before := lookups
	for _, id := range []string{"custom", ""} {
		h.Contracts = map[string]string{"Next": id}
		if h.Contract("Next") != id {
			t.Fatal("missing override")
		}
		if _, err := h.Load(data, manifest); err == nil || lookups != before {
			t.Fatal("override must invalidate the manifest without querying defaults", err, lookups)
		}
	}
}
