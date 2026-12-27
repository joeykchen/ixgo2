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

func TestClassExtensionNames(t *testing.T) {
	base, _ := workflow(t)
	a, b := testExtension("example.org/one"), testExtension("example.org/two")
	for _, pair := range [][2]string{{"", ""}, {"", "lib"}, {"lib", ""}, {"lib", "lib"}} {
		h := base
		if err := h.RegisterClassExtension("main.flow", pair[0], a); err != nil {
			t.Fatal(err)
		}
		err := h.RegisterClassExtension("Step.job", pair[1], b)
		if err == nil || !strings.Contains(err.Error(), a.PackagePath) || !strings.Contains(err.Error(), b.PackagePath) {
			t.Fatalf("%q: expected both paths, got %v", pair, err)
		}
		if len(h.Frontend.Declarations) != 1 || len(h.Bindings) != len(base.Bindings)+1 {
			t.Fatal("failed registration mutated host")
		}
		if err := h.RegisterClassExtension("Step.job", "other", b); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExtensionMethodAliases(t *testing.T) {
	const key = "example.org/lib.T.Read"
	const alias = "(example.org/lib.T).Read"
	method := ixgo2.DirectMethod(func(ixgo2.MethodCall) ixgo2.Value { return ixgo2.Value{} })
	h := xgo.Host{Bindings: ixgo2.Bindings{alias: method}}
	if err := h.AddPackageChecked("example.org/lib", "package lib", ixgo2.Bindings{key: method}); err == nil {
		t.Fatal("accepted duplicate method")
	}
	if len(h.Bindings) != 1 || h.Bindings[alias] == nil || len(h.Frontend.Declarations) != 0 {
		t.Fatal("failed registration mutated base")
	}
}
