package xgofront_test

import (
	"go/types"
	"testing"

	"github.com/joeykchen/ixgo2/xgofront"
)

func TestPatchImporter(t *testing.T) {
	const target = "example/units"
	base := check(t, target, []byte("package units;const Base=40;func V()int{return 1}"), nil)
	other := check(t, "example/b", []byte("package b"), nil)
	packages := xgofront.Packages{target: base, other.Path(): other}
	for _, path := range []string{target + "@patch", target} {
		patch := check(t, path, []byte("package units;const Offset=2;func V()int{return 42}"), nil)
		imp, err := xgofront.WithPatch(packages, target, patch)
		if err != nil {
			t.Fatal(err)
		}
		view, err := imp.Import(target)
		if err != nil {
			t.Fatal(err)
		}
		if view.Scope().Lookup("V") != patch.Scope().Lookup("V") || view.Scope().Lookup("Base") != base.Scope().Lookup("Base") || base.Scope().Lookup("Offset") != nil {
			t.Fatal("lost owner or mutated base")
		}
		if path != target {
			if got, err := imp.Import(path); err != nil || got != patch {
				t.Fatal(got, err)
			}
		}
		if got, err := imp.Import(other.Path()); err != nil || got != other {
			t.Fatal(got, err)
		}
		files := map[string][]byte{"main.xgo": []byte("import \"example/units\"\necho units.V()\n")}
		generate(t, xgofront.Config{Importer: imp}, files, "\""+path+"\"")
	}
	if _, err := xgofront.WithPatch(packages, "missing", base); err == nil {
		t.Fatal("patch accepted without base")
	}
	if _, err := xgofront.WithPatch(packages, target, types.NewPackage("x", "x")); err == nil {
		t.Fatal("incomplete patch accepted")
	}
}
