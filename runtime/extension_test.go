package runtime

import (
	"fmt"
	"maps"
	"testing"
)

func preparedWith(h Host, specs ...ExtensionSpec) (Host, error) {
	h.Extensions = specs
	return prepared(h)
}

func TestHostExtensions(t *testing.T) {
	base := Host{
		bindings: Bindings{"base": true},
		Adapters: Adapters{Contracts: map[string]uint64{"base": 1}},
		options:  LoadOptions{ScopedExits: []ScopedExit{{Scope: "base"}}},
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
	out, err := preparedWith(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	if out.bindings["example.org/ext.Value"] != 42 || out.Contracts["ext"] != 1 || len(out.options.ScopedExits) != 2 {
		t.Fatalf("extension was not installed: %+v", out)
	}
	if len(base.bindings) != 1 || len(base.Contracts) != 1 || len(base.options.ScopedExits) != 1 {
		t.Fatal("base host was mutated")
	}
	conflict := ExtensionSpec{
		PackagePath: "example.org/conflict",
		Bindings:    func() Bindings { return Bindings{"base": false} },
	}
	if _, err := preparedWith(base, spec, conflict); err == nil {
		t.Fatal("accepted a conflicting extension")
	}
	if len(base.bindings) != 1 || len(base.Contracts) != 1 || len(base.options.ScopedExits) != 1 {
		t.Fatal("failed registration mutated base")
	}
}

func TestPublicationExtensionIsolation(t *testing.T) {
	base := Host{
		Entries: []string{"main"}, bindings: Bindings{"base": SourcePackage{"base.go": "original"}},
		Adapters: Adapters{Contracts: map[string]uint64{"base.F": 1}},
		options:  LoadOptions{ScopedExits: []ScopedExit{{Scope: "base"}}},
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
			Contracts: maps.All(map[string]uint64{"example.org/a.F": 2})},
	} {
		if _, err := preparedWith(base, spec, bad); err == nil {
			t.Fatalf("accepted invalid extension %q", bad.PackagePath)
		}
	}
	out, err := preparedWith(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	base.Extensions = []ExtensionSpec{spec}
	opts, bindings, err := base.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	opts.ScopedExits[0].Scope = "changed"
	bindings["base"].(SourcePackage)["base.go"] = "changed"
	bindings["example.org/a.F"].(SourcePackage)["a.go"] = "changed"
	out.Contracts["base.F"] = 4
	if base.Entries[0] != "main" || base.options.ScopedExits[0].Scope != "base" ||
		base.bindings["base"].(SourcePackage)["base.go"] != "original" || src["a.go"] != "original" ||
		base.contract("base.F") != 1 || len(base.bindings) != 1 || len(base.Contracts) != 1 {
		t.Fatal("shared extension inputs")
	}
}

func BenchmarkPublicationExtensions(b *testing.B) {
	base := Host{bindings: make(Bindings)}
	for i := range 500 {
		base.bindings[fmt.Sprintf("example.org/framework.F%d", i)] = i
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
		if _, err := preparedWith(base, specs...); err != nil {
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
	a := spec(path, path+".T.Read")
	base := Host{}
	base.Extensions = []ExtensionSpec{a}
	if _, _, err := base.Snapshot(); err != nil {
		t.Fatal(err)
	}
	for _, b := range []ExtensionSpec{spec(path, path+".T.Write"), spec("other", path+".T.Read")} {
		next := base.Clone()
		next.Extensions = append(next.Extensions, b)
		if _, _, err := next.Snapshot(); err == nil {
			t.Fatal("accepted conflicting extension", b.PackagePath)
		}
	}
	base.Extensions = append(base.Extensions, spec("other", path+".(*T).Read"))
	if _, _, err := base.Snapshot(); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultContractConflict(t *testing.T) {
	base := Host{bindings: Bindings{"base": 42}, DefaultContract: func(name string) uint64 {
		if name == "base" {
			return 1
		}
		return 0
	}}
	spec := ExtensionSpec{PackagePath: "example.org/ext", Bindings: func() Bindings { return Bindings{"extra": 42} }}
	for _, v := range []uint64{0, 2} {
		spec.Contracts = maps.All(map[string]uint64{"base": v})
		if _, err := preparedWith(base, spec); err == nil {
			t.Error("overrode host revision", v)
		}
	}
	base.Contracts = map[string]uint64{"base": 0, "extra": 3}
	spec.Contracts = maps.All(map[string]uint64{"base": 1, "extra": 2})
	got, err := preparedWith(base, spec)
	if err != nil || got.contract("base") != 0 || got.contract("extra") != 3 {
		t.Fatal(got.Contracts, err)
	}
}

func TestPublicationMethodContracts(t *testing.T) {
	const path = "example.org/x.y"
	const ordinary = "(" + path + ".T).Read"
	plain := Host{DefaultContract: func(name string) uint64 {
		if name == ordinary {
			return 1
		}
		return 0
	}}
	if got := plain.contract(ordinary); got != 1 {
		t.Fatalf("rewrote a name without a direct method: %d", got)
	}
	method := DirectMethod(func(MethodCall) Value { return Value{} })
	for _, key := range []string{path + ".T.Read", path + ".(*T).Read"} {
		h := Host{
			bindings: Bindings{key: method}, Adapters: Adapters{Contracts: map[string]uint64{key: 0}},
			DefaultContract: func(string) uint64 { return 1 },
		}
		if got := h.contract(key); got != 0 {
			t.Errorf("lost zero override on %s: got %d", key, got)
		}
		if got := h.contract(ordinary); got != 1 {
			t.Errorf("rewrote literal lookup: %d", got)
		}
		h.Contracts[ordinary] = 2
		if _, _, err := h.Snapshot(); err == nil {
			t.Fatal("accepted a malformed method contract")
		}
	}
}

func TestContractUsesLiteralKeys(t *testing.T) {
	const name, alias = "pkg.(*T).M", "(*pkg.T).M"
	method := DirectMethod(func(MethodCall) Value { return Value{} })
	h := Host{
		bindings: Bindings{alias: method},
		Adapters: Adapters{Contracts: map[string]uint64{alias: 1}},
		DefaultContract: func(key string) uint64 {
			if key == name {
				return 2
			}
			return 3
		},
	}
	if got := h.contract(name); got != 2 || h.contract(alias) != 1 {
		t.Fatalf("nonliteral lookup: %d", got)
	}
	if _, _, err := h.Snapshot(); err == nil {
		t.Fatal("accepted invalid method key")
	}
}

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
				h, err := preparedWith(Host{}, groups...)
				if err != nil || len(h.bindings) != total {
					b.Fatal(err, len(h.bindings))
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
		Bindings:    func() Bindings { return Bindings{key: method} },
		ScopedExits: func(bindings Bindings) []ScopedExit {
			if bindings[key] == nil || bindings[alias] != nil {
				t.Fatal("scoped exit builder saw a different spelling from the linker")
			}
			return nil
		},
	}
	spec.Contracts = maps.All(map[string]uint64{key: 1})
	registered, err := preparedWith(Host{}, spec)
	if err != nil {
		t.Fatal(err)
	}
	registered.Contracts[key] = 2
	if got := registered.contract(key); got != 2 || registered.contract(alias) != 0 {
		t.Fatalf("wrong method revision %d", got)
	}
	// A non-method using the alternate spelling owns its literal contract.
	base := Host{bindings: Bindings{alias: 1}, Adapters: Adapters{Contracts: map[string]uint64{alias: 1}}}
	spec.Bindings = func() Bindings { return Bindings{key: method} }
	spec.ScopedExits, spec.Contracts = nil, nil
	out, err := preparedWith(base, spec)
	if err != nil || out.contract(alias) != 1 || out.contract(key) != 0 {
		t.Fatal("rewrote ordinary binding", out, err)
	}
}

func TestExtensionStaging(t *testing.T) {
	const alias, key = "(example.org/p.T).Read", "example.org/p.T.Read"
	method := DirectMethod(func(MethodCall) Value { return Value{} })
	files := SourcePackage{"p.go": "original"}
	base := Host{bindings: Bindings{key: method, "p": files}}
	spec := ExtensionSpec{
		PackagePath: "lib",
		Bindings:    func() Bindings { return Bindings{"lib.F": 1} },
		ScopedExits: func(b Bindings) []ScopedExit {
			if b[alias] != nil || b[key] == nil || b["lib.F"] != 1 || b["later.F"] != nil {
				t.Fatal("builder must see only the current batch prefix", b)
			}
			b["p"].(SourcePackage)["p.go"] = "private"
			return nil
		},
	}
	later := ExtensionSpec{PackagePath: "later", Bindings: func() Bindings {
		return Bindings{"later.F": 2, key: method}
	}}
	if _, err := preparedWith(base, spec, later); err == nil {
		t.Fatal("accepted duplicate method keys across extensions")
	}
	if files["p.go"] != "original" || base.bindings[key] == nil || len(base.bindings) != 2 {
		t.Fatal("failed batch modified the base")
	}
	// Both the base and an ordinary clone remain editable, in their original spelling.
	clone := base.bindings.Clone()
	clone["p"].(SourcePackage)["p.go"] = "edited"
	if clone[key] == nil || files["p.go"] != "original" {
		t.Fatal("clone lost its original spelling or shared a source file")
	}
	base.bindings[alias] = method
	spec.Bindings = func() Bindings { t.Fatal("built extension before detecting a base conflict"); return nil }
	if _, err := preparedWith(base, spec); err == nil {
		t.Fatal("ignored a later edit to the base")
	}
}
