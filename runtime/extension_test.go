package runtime

import (
	"fmt"
	"maps"
	"testing"
)

func TestPublicationHostWithExtensions(t *testing.T) {
	base := PublicationHost{
		Bindings:  Bindings{"base": true},
		Contracts: map[string]uint64{"base": 1},
		Options:   LoadOptions{ScopedExits: []ScopedExit{{Scope: "base"}}},
	}
	spec := ExtensionSpec{
		PackagePath: "example.org/ext",
		Bindings: func() Bindings {
			return Bindings{"example.org/ext.Value": 42}
		},
		Contracts: maps.All(map[string]uint64{"ext": 1}),
		ScopedExits: func(Bindings) []ScopedExit {
			return []ScopedExit{{Scope: "example.org/ext.Scope"}}
		},
	}
	out, err := base.WithExtensions(spec)
	if err != nil {
		t.Fatal(err)
	}
	if out.Bindings["example.org/ext.Value"] != 42 || out.Contracts["ext"] != 1 || len(out.Options.ScopedExits) != 2 {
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
		Contracts: map[string]uint64{"base.F": 1},
		Options:   LoadOptions{ScopedExits: []ScopedExit{{Scope: "base"}}},
	}
	src := SourcePackage{"a.go": "original"}
	spec := ExtensionSpec{
		PackagePath: "example.org/a",
		Bindings:    func() Bindings { return Bindings{"example.org/a.F": src} },
		Contracts:   maps.All(map[string]uint64{"example.org/a.F": 1}),
	}
	for _, bad := range []ExtensionSpec{
		{}, {PackagePath: "example.org/b"},
		{PackagePath: "base", Bindings: func() Bindings { return nil }},
		{PackagePath: spec.PackagePath, Bindings: func() Bindings { return Bindings{"other": 2} }},
		{PackagePath: "example.org/b", Bindings: spec.Bindings},
		{PackagePath: "example.org/b", Bindings: func() Bindings { return Bindings{"invalid": nil} }},
		{PackagePath: "example.org/b", Bindings: func() Bindings { return nil },
			Contracts: maps.All(map[string]uint64{"base.F": 2})},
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
	out.Contracts["base.F"] = 4
	if base.Entries[0] != "main" || base.Options.ScopedExits[0].Scope != "base" ||
		base.Bindings["base"].(SourcePackage)["base.go"] != "original" || src["a.go"] != "original" ||
		base.Contract("base.F") != 1 || len(base.Bindings) != 1 || len(base.Contracts) != 1 {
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
			Contracts:   maps.All(map[string]uint64{path + ".Read": 1}),
		})
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := base.WithExtensions(specs...); err != nil {
			b.Fatal(err)
		}
	}
}

func TestPublicationExtensionConflicts(t *testing.T) {
	const path = "example.org/ext"
	method := DirectMethod(func(MethodCall) Value { return Value{} })
	spec := func(pkg, key string) ExtensionSpec {
		return ExtensionSpec{PackagePath: pkg, Bindings: func() Bindings { return Bindings{key: method} }}
	}
	a := spec(path, "("+path+".T).Read")
	base := PublicationHost{}
	first, err := base.WithExtensions(a)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []ExtensionSpec{spec(path, path+".T.Write"), spec("other", path+".T.Read")} {
		if _, err := base.WithExtensions(a, b); err == nil {
			t.Error("batch accepted conflict", b.PackagePath)
		}
		if _, err := first.WithExtensions(b); err == nil {
			t.Error("chained registration accepted conflict", b.PackagePath)
		}
	}
	if _, err := first.WithExtensions(spec("other", path+".(*T).Read")); err != nil {
		t.Fatal(err)
	}
}

func TestPublicationMethodContracts(t *testing.T) {
	const path = "example.org/x.y"
	const ordinary = "(" + path + ".T).Read"
	plain := PublicationHost{DefaultContract: func(name string) uint64 {
		if name == ordinary {
			return 1
		}
		return 0
	}}
	if got := plain.Contract(ordinary); got != 1 {
		t.Fatalf("rewrote a name without a direct method: %d", got)
	}
	method := DirectMethod(func(MethodCall) Value { return Value{} })
	for _, names := range [][]string{
		{path + ".T.Read", path + ".(T).Read", "(" + path + ".T).Read"},
		{path + ".(*T).Read", "(*" + path + ".T).Read"},
	} {
		for _, binding := range names {
			for _, key := range names {
				h := PublicationHost{
					Bindings: Bindings{binding: method}, Contracts: map[string]uint64{key: 0},
					DefaultContract: func(name string) uint64 { return 1 },
				}
				for _, query := range names {
					if got := h.Contract(query); got != 0 {
						t.Errorf("binding %s, contract %s, query %s: got %d", binding, key, query, got)
					}
				}
				if key != names[0] {
					h.Contracts[names[0]] = 2
					if _, err := h.WithExtensions(ExtensionSpec{PackagePath: path, Bindings: func() Bindings { return nil }}); err == nil {
						t.Errorf("missed conflicting revisions for %s and %s", key, names[0])
					}
				}
			}
		}
	}
}

func TestContractChecksRawAliases(t *testing.T) {
	const name, alias = "pkg.(*T).M", "(*pkg.T).M"
	method := DirectMethod(func(MethodCall) Value { return Value{} })
	h := PublicationHost{
		Bindings:  Bindings{alias: method, "(pkg.V).F": method, "pkg.(V).F": method},
		Contracts: map[string]uint64{alias: 1},
		DefaultContract: func(key string) uint64 {
			if key == name {
				return 2
			}
			return 3
		},
	}
	if got := h.Contract(name); got != 2 {
		t.Fatalf("used an alias on a conflicting host: %d", got)
	}
	delete(h.Bindings, "pkg.(V).F")
	if got := h.Contract(name); got != 1 || h.Bindings[alias] == nil || h.Contracts[alias] != 1 {
		t.Fatalf("lookup after editing the host: %d, %v", got, h.Contracts)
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

func TestExtensionMethodIdentity(t *testing.T) {
	const path = "example.org/lib"
	const key = path + ".(*Number).Read"
	const alias = "(*" + path + ".Number).Read"
	method := DirectMethod(func(MethodCall) Value { return Value{} })
	spec := ExtensionSpec{
		PackagePath: path,
		Bindings:    func() Bindings { return Bindings{alias: method} },
		ScopedExits: func(bindings Bindings) []ScopedExit {
			if bindings[key] == nil || bindings[alias] != nil {
				t.Fatal("scoped exit builder saw a different spelling from the linker")
			}
			return nil
		},
	}
	spec.Contracts = maps.All(map[string]uint64{alias: 1})
	registered, err := (PublicationHost{}).WithExtensions(spec)
	if err != nil {
		t.Fatal(err)
	}
	registered.Contracts[key] = 2
	if got := registered.Contract(alias); got != 2 {
		t.Fatalf("canonical override left stale alias revision %d", got)
	}
	// A non-method using the alternate spelling owns its literal contract.
	base := PublicationHost{Bindings: Bindings{alias: 1}, Contracts: map[string]uint64{alias: 1}}
	spec.Bindings = func() Bindings { return Bindings{key: method} }
	spec.ScopedExits, spec.Contracts = nil, nil
	out, err := base.WithExtensions(spec)
	if err != nil || out.Contract(alias) != 1 || out.Contract(key) != 0 {
		t.Fatal("rewrote ordinary binding", out, err)
	}
}

func TestExtensionStaging(t *testing.T) {
	const alias, key = "(example.org/p.T).Read", "example.org/p.T.Read"
	method := DirectMethod(func(MethodCall) Value { return Value{} })
	files := SourcePackage{"p.go": "original"}
	base := PublicationHost{Bindings: Bindings{alias: method, "p": files}}
	spec := ExtensionSpec{
		PackagePath: "lib",
		Bindings:    func() Bindings { return Bindings{"lib.F": 1} },
		ScopedExits: func(b Bindings) []ScopedExit {
			if b[alias] != nil || b[key] == nil || b["lib.F"] != 1 || b["later.F"] != nil {
				t.Fatal("builder must see just the normalized prefix", b)
			}
			b["p"].(SourcePackage)["p.go"] = "private"
			return nil
		},
	}
	later := ExtensionSpec{PackagePath: "later", Bindings: func() Bindings {
		return Bindings{"later.F": 2, "example.org/p.(T).Read": method}
	}}
	if _, err := base.WithExtensions(spec, later); err == nil {
		t.Fatal("accepted conflicting spellings across extensions")
	}
	if files["p.go"] != "original" || base.Bindings[alias] == nil || len(base.Bindings) != 2 {
		t.Fatal("failed batch modified the base")
	}
	// Both the base and an ordinary clone remain editable, in their original spelling.
	clone := base.Bindings.Clone()
	clone["p"].(SourcePackage)["p.go"] = "edited"
	if clone[alias] == nil || files["p.go"] != "original" {
		t.Fatal("clone lost its original spelling or shared a source file")
	}
	base.Bindings[key] = 1
	spec.Bindings = func() Bindings { t.Fatal("built extension before detecting a base conflict"); return nil }
	if _, err := base.WithExtensions(spec); err == nil {
		t.Fatal("ignored a later edit to the base")
	}
}
