package xgo_test

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
)

func testExtension(path string) xgo.ExtensionSpec {
	return xgo.ExtensionSpec{
		PackagePath:  path,
		Declarations: "package lib\nfunc Double(int) int",
		Bindings: func() ixgo2.Bindings {
			return ixgo2.Bindings{path + ".Double": func(n int) int { return 2 * n }}
		},
	}
}

func TestExtensionBatch(t *testing.T) {
	base := xgo.Host{Bindings: ixgo2.Bindings{"keep": 1}}
	a, b := testExtension("example.org/a"), testExtension("example.org/b")
	for _, bad := range []xgo.ExtensionSpec{a, {PackagePath: "example.org/c"},
		{PackagePath: "example.org/c", Bindings: a.Bindings},
		{PackagePath: "example.org/c", Bindings: func() ixgo2.Bindings { return ixgo2.Bindings{"keep": 2} }},
	} {
		h := base
		if err := h.RegisterExtensions(a, b, bad); err == nil || !maps.Equal(h.Bindings, base.Bindings) || len(h.Frontend.Declarations) != 0 {
			t.Fatalf("batch did not roll back: %v", err)
		}
	}
	h := base
	if err := h.RegisterExtensions(a, b); err != nil {
		t.Fatal(err)
	}
	if len(h.Bindings) != 3 || len(h.Frontend.Declarations) != 2 || len(base.Bindings) != 1 || len(base.Frontend.Declarations) != 0 {
		t.Fatal("batch changed the original host")
	}
	a.Bindings = func() ixgo2.Bindings { t.Fatal("built duplicate package"); return nil }
	if err := h.RegisterExtensions(a); err == nil || !strings.Contains(err.Error(), a.PackagePath) {
		t.Fatal(err)
	}
}

func TestClassExtensionAtomic(t *testing.T) {
	base := xgo.Host{}
	base.Frontend.GoxMod = []byte("xgo 1.8.0\nproject main.flow Root example.org/base\nclass -embed *.job Work\n")
	spec := testExtension("example.org/a")
	h := base
	if err := h.RegisterClassExtension("main.flow", "tools", spec); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ alias, path string }{
		{"other", spec.PackagePath}, {"tools", "example.org/b"}, {"bad-name", "example.org/c"}, {"empty", ""},
	} {
		if err := h.RegisterClassExtension("main.flow", tc.alias, testExtension(tc.path)); err == nil {
			t.Fatalf("accepted %q as %q", tc.path, tc.alias)
		}
	}
	project, _, err := h.Frontend.ClassInfo("Step.job")
	if err != nil || project == nil || len(project.Import) != 1 || project.Import[0].Name != "tools" ||
		len(h.Bindings) != 1 || len(h.Frontend.Declarations) != 1 {
		t.Fatal("partial registration", project, err)
	}
	project, _, err = base.Frontend.ClassInfo("main.flow")
	if err != nil || project == nil || len(project.Import) != 0 || len(base.Bindings) != 0 {
		t.Fatal("original host changed", project, err)
	}
}

func TestClassExtensionImportNames(t *testing.T) {
	base, _ := workflow(t)
	// The first library has only native functions. The second also ships
	// a source file. Both declare package lib, independent of their paths.
	a, b := testExtension("example.org/one/v2"), testExtension("example.org/go-tools")
	b.Bindings = func() ixgo2.Bindings {
		return ixgo2.Bindings{
			b.PackagePath:             ixgo2.SourcePackage{"lib.go": "package lib"},
			b.PackagePath + ".Double": func(n int) int { return n * 3 },
		}
	}
	for _, pair := range [][2]string{{"", ""}, {"", "lib"}, {"lib", ""}, {"left", "right"}} {
		h := base.Clone()
		var got int
		h.Bindings["record"] = func(n int) { got = n }
		if err := h.RegisterClassExtension("main.flow", pair[0], a); err != nil {
			t.Fatal(err)
		}
		second := b
		if pair[0] != "left" {
			second.Bindings = func() ixgo2.Bindings { t.Fatal("built conflicting extension"); return nil }
		}
		err := h.RegisterClassExtension("Step.job", pair[1], second)
		script, want := "record lib.Double(2)", 4
		if pair[0] == "left" {
			if err != nil {
				t.Fatal(err)
			}
			script, want = "record left.Double(2)+right.Double(2)", 10
		} else if err == nil || !strings.Contains(err.Error(), "lib") ||
			h.Frontend.Declarations[b.PackagePath] != "" || h.Bindings[b.PackagePath+".Double"] != nil {
			t.Errorf("imports %q: conflict did not roll back: %v", pair, err)
		}
		if _, err := h.Run(map[string][]byte{"main.flow": []byte(script)}); err != nil || got != want {
			t.Errorf("imports %q: got %d, %v, want %d", pair, got, err, want)
		}
	}
	var h xgo.Host
	// An unused registration must not require a Go identifier as its path suffix.
	if err := h.RegisterExtensions(b); err != nil {
		t.Fatal(err)
	}
	if err := h.RegisterClassExtension("unknown.ext", "", a); err != nil || h.Frontend.Declarations[a.PackagePath] == "" {
		t.Fatal("missing explicit import for unknown project", err)
	}
	if _, err := h.Run(map[string][]byte{"main.xgo": []byte("import \"example.org/one/v2\"\nif lib.Double(2) != 4 { panic(1) }")}); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkRegisterExtensions(b *testing.B) {
	base := xgo.Host{Bindings: make(ixgo2.Bindings)}
	base.Frontend.API = make([]byte, 120000)
	for i := range 500 {
		base.Bindings[fmt.Sprintf("example.org/framework.F%d", i)] = i
	}
	var specs []xgo.ExtensionSpec
	for i := range 8 {
		specs = append(specs, testExtension(fmt.Sprintf("example.org/lib%d", i)))
	}
	b.ReportAllocs()
	for b.Loop() {
		h := base
		if err := h.RegisterExtensions(specs...); err != nil {
			b.Fatal(err)
		}
	}
}

func TestExtensionMethodAliases(t *testing.T) {
	const path = "example.org/lib"
	method := ixgo2.DirectMethod(func(ixgo2.MethodCall) ixgo2.Value { return ixgo2.Value{} })
	h := xgo.Host{Bindings: ixgo2.Bindings{"(" + path + ".T).Read": method}}
	if err := h.AddPackageChecked(path, "package lib", ixgo2.Bindings{path + ".T.Read": method}); err == nil || len(h.Bindings) != 1 || len(h.Frontend.Declarations) != 0 {
		t.Fatal("alias collision committed", err)
	}
}
