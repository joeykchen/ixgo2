package runtime

import (
	"fmt"
	"testing"
)

func TestPublicationHostWithExtensions(t *testing.T) {
	base := PublicationHost{
		Bindings:  Bindings{"base": true},
		Contracts: map[string]string{"base": "v1"},
		Options:   LoadOptions{ScopedExits: []ScopedExit{{Scope: "base"}}},
	}
	spec := ExtensionSpec{
		PackagePath: "example.org/ext",
		Bindings: func() Bindings {
			return Bindings{"example.org/ext.Value": 42}
		},
		Contracts: func() map[string]string { return map[string]string{"ext": "v1"} },
		ScopedExits: func(Bindings) []ScopedExit {
			return []ScopedExit{{Scope: "example.org/ext.Scope"}}
		},
	}
	out, err := base.WithExtensions(spec)
	if err != nil {
		t.Fatal(err)
	}
	if out.Bindings["example.org/ext.Value"] != 42 || out.Contracts["ext"] != "v1" || len(out.Options.ScopedExits) != 2 {
		t.Fatalf("extension was not installed: %+v", out)
	}
	if len(base.Bindings) != 1 || len(base.Contracts) != 1 || len(base.Options.ScopedExits) != 1 {
		t.Fatal("base host was mutated")
	}
	conflict := ExtensionSpec{
		PackagePath: "example.org/conflict",
		Bindings:    func() Bindings { return Bindings{"base": false} },
	}
	if _, err := base.WithExtensions(spec, conflict); err == nil {
		t.Fatal("accepted a conflicting extension")
	}
	if len(base.Bindings) != 1 || len(base.Contracts) != 1 || len(base.Options.ScopedExits) != 1 {
		t.Fatal("failed registration mutated base")
	}
}

func TestPublicationExtensionIsolation(t *testing.T) {
	base := PublicationHost{
		Entries: []string{"main"}, Bindings: Bindings{"base": SourcePackage{"base.go": "original"}},
		Contracts: map[string]string{"base.F": "v1"},
		Options:   LoadOptions{ScopedExits: []ScopedExit{{Scope: "base"}}},
	}
	src := SourcePackage{"a.go": "original"}
	spec := ExtensionSpec{
		PackagePath: "example.org/a",
		Bindings:    func() Bindings { return Bindings{"example.org/a.F": src} },
		Contracts:   func() map[string]string { return map[string]string{"example.org/a.F": "v1"} },
	}
	for _, bad := range []ExtensionSpec{
		{}, {PackagePath: "example.org/b"},
		{PackagePath: "base", Bindings: func() Bindings { return nil }},
		{PackagePath: spec.PackagePath, Bindings: func() Bindings { return Bindings{"other": 2} }},
		{PackagePath: "example.org/b", Bindings: spec.Bindings},
		{PackagePath: "example.org/b", Bindings: func() Bindings { return Bindings{"invalid": nil} }},
		{PackagePath: "example.org/b", Bindings: func() Bindings { return nil },
			Contracts: func() map[string]string { return map[string]string{"base.F": "v2"} }},
	} {
		if _, err := base.WithExtensions(spec, bad); err == nil {
			t.Fatalf("accepted invalid extension %q", bad.PackagePath)
		}
	}
	out, err := base.WithExtensions(spec)
	if err != nil {
		t.Fatal(err)
	}
	out.Entries[0] = "changed"
	out.Options.ScopedExits[0].Scope = "changed"
	out.Bindings["base"].(SourcePackage)["base.go"] = "changed"
	out.Bindings["example.org/a.F"].(SourcePackage)["a.go"] = "changed"
	out.Contracts["base.F"] = "changed"
	if base.Entries[0] != "main" || base.Options.ScopedExits[0].Scope != "base" ||
		base.Bindings["base"].(SourcePackage)["base.go"] != "original" || src["a.go"] != "original" ||
		base.Contract("base.F") != "v1" || len(base.Bindings) != 1 || len(base.Contracts) != 1 {
		t.Fatal("shared extension inputs")
	}
}

func BenchmarkPublicationExtensions(b *testing.B) {
	base := PublicationHost{Bindings: make(Bindings)}
	for i := range 500 {
		base.Bindings[fmt.Sprintf("example.org/framework.F%d", i)] = i
	}
	var specs []ExtensionSpec
	for i := range 8 {
		path := fmt.Sprintf("example.org/lib%d", i)
		specs = append(specs, ExtensionSpec{
			PackagePath: path,
			Bindings:    func() Bindings { return Bindings{path: SourceFingerprint("v1"), path + ".Read": i} },
			Contracts:   func() map[string]string { return map[string]string{path + ".Read": "v1"} },
		})
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := base.WithExtensions(specs...); err != nil {
			b.Fatal(err)
		}
	}
}

// Hold the symbol count fixed to expose repeated copies of earlier groups.
func BenchmarkExtensionGrouping(b *testing.B) {
	const total = 1024
	for _, count := range []int{1, 8, 32, 64} {
		groups := make([]ExtensionSpec, count)
		for j := range groups {
			path := fmt.Sprintf("example.org/ext%d", j)
			symbols := make(Bindings)
			for n := range total / count {
				symbols[fmt.Sprintf("%s.F%d", path, n)] = func() int { return 1 }
			}
			groups[j] = ExtensionSpec{PackagePath: path, Bindings: symbols.Clone}
		}
		b.Run(fmt.Sprintf("parts=%02d", count), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				h, err := (PublicationHost{}).WithExtensions(groups...)
				if err != nil || len(h.Bindings) != total {
					b.Fatal(err, len(h.Bindings))
				}
			}
		})
	}
}

func TestExtensionIdentities(t *testing.T) {
	const path = "example.org/lib"
	const key = path + ".(*Number).Read"
	const alias = "(*" + path + ".Number).Read"
	method := DirectMethod(func(MethodCall) Value { return Value{} })
	spec := func(path, name string, v any) ExtensionSpec {
		return ExtensionSpec{PackagePath: path, Bindings: func() Bindings { return Bindings{name: v} }}
	}
	first := spec(path, alias, method)
	first.ScopedExits = func(bindings Bindings) []ScopedExit {
		if bindings[key] == nil || bindings[alias] != nil {
			t.Fatal("scoped exit builder saw a different spelling from the linker")
		}
		return nil
	}
	for _, other := range []ExtensionSpec{spec(path, "different", 42), spec("other", key, method)} {
		base := PublicationHost{}
		if _, err := base.WithExtensions(first, other); err == nil {
			t.Fatal("accepted duplicates in one batch")
		}
		h, err := base.WithExtensions(first)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.WithExtensions(other); err == nil {
			t.Fatal("accepted duplicates in successive batches")
		}
		if _, err := base.WithExtensions(other); err != nil {
			t.Fatal("reservations leaked to base host", err)
		}
	}
	base := PublicationHost{Bindings: Bindings{alias: method}, Contracts: map[string]string{alias: "v1"}}
	if _, err := base.WithExtensions(spec(path, key, method)); err == nil {
		t.Fatal("accepted existing method under alternate name")
	}
	both := ExtensionSpec{PackagePath: path, Bindings: func() Bindings { return Bindings{alias: method, key: method} }}
	if _, err := (PublicationHost{}).WithExtensions(both); err == nil {
		t.Fatal("accepted two spellings in one extension")
	}
	revision := ExtensionSpec{
		PackagePath: path, Bindings: func() Bindings { return nil },
		Contracts: func() map[string]string { return map[string]string{key: "v2"} },
	}
	if _, err := base.WithExtensions(revision); err == nil {
		t.Fatal("accepted conflicting revision")
	}
	base.Bindings[alias] = 1
	out, err := base.WithExtensions(spec(path, key, 2))
	if err != nil || out.Contract(alias) != "v1" || out.Contract(key) != "" {
		t.Fatal("rewrote ordinary binding", out, err)
	}
}
