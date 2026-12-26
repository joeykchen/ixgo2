package compiler

import (
	"testing"

	"github.com/joeykchen/ixgo2/runtime"
)

func TestOptionsCloneOwnsMutableInputs(t *testing.T) {
	original := Options{
		BuildTags:   []string{"linux"},
		ScopedExits: []runtime.ScopedExit{{Scope: "scope"}},
		Patches:     map[string]runtime.SourcePackage{"pkg": {"file.go": "package pkg"}},
		initImports: map[string][]string{"": {"pkg"}},
	}
	clone := original.Clone()
	clone.BuildTags[0] = "windows"
	clone.ScopedExits[0].Scope = "other"
	clone.Patches["pkg"]["file.go"] = "changed"
	clone.initImports[""][0] = "other"
	clone.Patches["new"] = runtime.SourcePackage{"new.go": "package new"}
	clone.initImports["new"] = []string{"new"}

	if original.BuildTags[0] != "linux" || original.ScopedExits[0].Scope != "scope" {
		t.Fatalf("clone changed option slices: %#v", original)
	}
	if got := original.Patches["pkg"]["file.go"]; got != "package pkg" || original.Patches["new"] != nil {
		t.Fatalf("clone changed patches: %#v", original.Patches)
	}
	if got := original.initImports[""][0]; got != "pkg" || original.initImports["new"] != nil {
		t.Fatalf("clone changed init imports: %#v", original.initImports)
	}
}
