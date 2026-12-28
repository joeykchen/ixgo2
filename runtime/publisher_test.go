package runtime

import (
	"fmt"
	"maps"
	"slices"
	"testing"
)

func TestPublisherIsolation(t *testing.T) {
	const pkg = "example.org/units/v2"
	const key = pkg + ".Scale"
	const raw = "example.org/local"
	const name = raw + ".Rate"
	src := SourcePackage{"rate.go": "package local"}
	base := PublicationHost{
		Target: "js/wasm", Entries: []string{"main"},
		Bindings: Bindings{raw: src, name: 1}, Contracts: map[string]uint64{name: 1},
	}
	defaults := NewPublisher(base)
	// No options: use the original tables without copying. No mutable
	// maps from this host are exposed through the public publisher.
	h, err := defaults.host()
	if err != nil || h.Target != base.Target || len(h.Entries) != 1 {
		t.Fatal(h.Target, err)
	}
	custom := defaults
	custom.Entries = []string{"Calculate"}
	custom.Extensions = []ExtensionSpec{{
		PackagePath: pkg,
		Bindings:    func() Bindings { return Bindings{key: 2} },
		Contracts:   maps.All(map[string]uint64{key: 3}),
	}}
	custom.ExtraPaths = []string{pkg, "example.org/extra", pkg}
	if paths := custom.ExtensionPaths(); !slices.Equal(paths, []string{"example.org/extra", pkg}) || custom.ExtraPaths[0] != pkg {
		t.Fatal(paths, custom.ExtraPaths)
	}
	calls := 0
	custom.Registrations = []func(Bindings){func(b Bindings) {
		if b[key] != 2 || b[name] != 1 || b[raw].(SourcePackage)["rate.go"] != "package local" {
			t.Fatal("stale or missing binding")
		}
		b[raw].(SourcePackage)["rate.go"] = "private"
		b[name] = 3
		calls++
	}}
	contracts := map[string]uint64{name: 2}
	custom.Contracts = contracts
	for range 2 {
		local, err := custom.host()
		if err != nil || local.Bindings[name] != 3 || local.Contract(name) != 2 || local.Contract(key) != 3 || local.Entries[0] != "Calculate" {
			t.Fatal(local.Bindings, local.Contracts, err)
		}
		local.Contracts[name] = 4
	}
	onlyContracts := defaults
	onlyContracts.Contracts = custom.Contracts
	revised, err := onlyContracts.host()
	if err != nil || revised.Contract(name) != 2 {
		t.Fatal(err)
	}
	if calls != 2 || src["rate.go"] != "package local" || base.Bindings[name] != 1 || base.Bindings[key] != nil || h.Contract(name) != 1 || contracts[name] != 2 {
		t.Fatal("shared mutable state", calls, h.Contracts)
	}
}

func TestPublisherValidation(t *testing.T) {
	empty := NewPublisher(PublicationHost{})
	empty.Registrations = []func(Bindings){func(b Bindings) { b["default"] = true }}
	h, err := empty.host()
	if err != nil || !maps.Equal(h.Bindings, Bindings{"default": true}) {
		t.Fatal(err, h.Bindings)
	}
	bad := empty
	bad.Registrations = []func(Bindings){func(Bindings) { t.Fatal("invoked registration before validation") }, nil}
	duplicate := empty
	ext := ExtensionSpec{PackagePath: "example.org/units", Bindings: func() Bindings { return nil }}
	duplicate.Extensions = []ExtensionSpec{ext, ext}
	missing := empty
	missing.ExtraPaths = []string{""}
	for _, p := range []Publisher{{}, bad, duplicate, missing} {
		if q, m, err := p.Inspect(nil); q != nil || m.ImageID != "" || err == nil {
			t.Fatal(q, err)
		}
		if q, err := p.Load(nil, Manifest{}); q != nil || err == nil {
			t.Fatal(q, err)
		}
		if q, err := p.LoadBytecode(nil); q != nil || err == nil {
			t.Fatal(q, err)
		}
	}
}

func BenchmarkPublisher(b *testing.B) {
	table := Bindings{}
	for i := range 500 {
		table[fmt.Sprintf("example.org/framework.F%d", i)] = i
	}
	p := NewPublisher(PublicationHost{Bindings: table})
	for _, mode := range []string{"default", "registered"} {
		if mode == "registered" {
			p.Registrations = []func(Bindings){func(t Bindings) { t["private"] = 1 }}
		}
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := p.host(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestPublisherClone(t *testing.T) {
	a := Adapters{
		Extensions: []ExtensionSpec{{PackagePath: "generated", Bindings: func() Bindings {
			return Bindings{"generated.Scale": 3}
		}}},
		ExtraPaths:    []string{"manual"},
		Registrations: []func(Bindings){func(b Bindings) { b["scale"] = b["generated.Scale"] }},
		Contracts:     map[string]uint64{"scale": 42},
	}
	orig := NewPublisher(PublicationHost{})
	orig.Adapters = a
	orig.Entries = []string{"main"}
	p := orig.Clone()
	clear(orig.Entries)
	clear(a.Extensions)
	clear(a.ExtraPaths)
	clear(a.Registrations)
	clear(a.Contracts)
	if paths := p.ExtensionPaths(); !slices.Equal(paths, []string{"generated", "manual"}) {
		t.Fatal(paths)
	}
	h, err := p.host()
	if err != nil || !slices.Equal(h.Entries, []string{"main"}) || h.Bindings["scale"] != 3 || h.Contract("scale") != 42 {
		t.Fatal(h.Bindings, h.Contracts, err)
	}
}
