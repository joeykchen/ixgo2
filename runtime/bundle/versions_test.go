package bundle_test

import (
	"runtime/debug"
	"testing"

	"github.com/joeykchen/ixgo2/runtime/bundle"
)

func TestModuleVersion(t *testing.T) {
	if got := bundle.ModuleVersion(nil, "example.org/app"); got != "(devel)" {
		t.Fatal(got)
	}
	info := &debug.BuildInfo{
		Main: debug.Module{Path: "example.org/app", Version: "v1.0.0"},
		Deps: []*debug.Module{
			{Path: "example.org/app/tools", Replace: &debug.Module{Version: "v1.1.0"}},
			{Path: "example.org/local", Version: "v1.2.0", Replace: &debug.Module{Path: "./local"}},
		},
	}
	for path, want := range map[string]string{
		"example.org/app/tools": "v1.1.0", "example.org/app/tools/ledger": "v1.1.0",
		"example.org/app/toolset": "v1.0.0", "example.org/application": "(devel)", "example.org/local": "(devel)",
	} {
		if got := bundle.ModuleVersion(info, path); got != want {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
}
