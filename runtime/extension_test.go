package runtime

import "testing"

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
