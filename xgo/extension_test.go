package xgo_test

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/goplus/mod/modfile"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
)

func staticExtension(path, declarations string, b ixgo2.Bindings) xgo.ExtensionSpec {
	return xgo.ExtensionSpec{PackagePath: path, Declarations: declarations, Bindings: func() ixgo2.Bindings { return b }}
}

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

func TestEmptyExtensions(t *testing.T) {
	opts, specs, err := xgo.ProjectExtensions("main.flow")
	if err != nil || len(opts) != 0 || len(specs) != 0 {
		t.Fatalf("empty selection returned %d options, %d specs, %v", len(opts), len(specs), err)
	}
	h := &xgo.Host{}
	apply := xgo.WithExtensions("main.flow")
	if err := apply(h); err != nil || h.Bindings != nil || h.Frontend.Declarations != nil {
		t.Fatal("empty option changed the host", err)
	}
	if err := apply(nil); err == nil {
		t.Fatal("accepted a nil host")
	}
}

func TestProjectExtensions(t *testing.T) {
	base, _ := workflow(t)
	pair := func(path string) xgo.ProjectExtension {
		src := testExtension(path)
		return xgo.ProjectExtension{Source: src, Runtime: ixgo2.ExtensionSpec{PackagePath: path, Bindings: src.Bindings}}
	}
	a, b := pair("example.org/one/v2"), pair("example.org/two")
	request := []xgo.ProjectExtension{a, b.As("other")}
	opts, player, err := xgo.ProjectExtensions("main.flow", request...)
	if err != nil {
		t.Fatal(err)
	}
	clear(request)
	if len(opts) != 1 || len(player) != 2 || player[0].PackagePath != a.Source.PackagePath || player[1].PackagePath != b.Source.PackagePath {
		t.Fatal("inconsistent extension order", player)
	}
	target := ixgo2.Host{}
	target.Extensions = player
	if _, _, err := target.Snapshot(); err != nil {
		t.Fatal(err)
	}
	clear(player)
	h, err := base.With(opts...)
	if err != nil {
		t.Fatal(err)
	}
	var got int
	h.Bindings["record"] = func(n int) { got = n }
	if _, err := h.Run(map[string][]byte{"main.flow": []byte("record lib.Double(10)+other.Double(11)")}); err != nil || got != 42 {
		t.Fatal(got, err)
	}
	// A single package can conflict with a previous batch's implicit name.
	third := pair("example.org/three")
	third.Source.Bindings = func() ixgo2.Bindings { t.Fatal("created conflicting bindings"); return nil }
	single, _, err := xgo.ProjectExtensions("main.flow", third)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.With(single...); err == nil || !strings.Contains(err.Error(), "lib") {
		t.Fatal("accepted a second lib import", err)
	}
	mismatch := b.As("other")
	mismatch.Runtime.PackagePath = "example.org/three"
	for _, bad := range []xgo.ProjectExtension{a.As("different"), b, b.As("invalid-name"), b.As("_"), mismatch, {Source: b.Source.As("other")}} {
		if opts, rt, err := xgo.ProjectExtensions("main.flow", a, bad); err == nil || opts != nil || rt != nil {
			t.Fatal("exposed partial extension pair", bad, err)
		}
	}
	if opts, rt, err := xgo.ProjectExtensions("", a.As("lib")); err == nil || opts != nil || rt != nil {
		t.Fatal("accepted alias without class imports")
	}
	// Actual symbols are known only when the option runs. No partial
	// installation may survive a later native binding conflict.
	conflict := b.As("other")
	conflict.Source.Bindings = a.Source.Bindings
	opts, _, err = xgo.ProjectExtensions("main.flow", a, conflict)
	if err != nil || len(opts) != 1 {
		t.Fatalf("expected one atomic option, got %d, %v", len(opts), err)
	}
	next := base
	if err := opts[0](&next); err == nil {
		t.Fatal("accepted conflicting binding")
	}
	project, _, err := next.Frontend.ClassInfo("main.flow")
	if err != nil || len(project.Import) != 0 || next.Bindings[a.Source.PackagePath+".Double"] != nil || next.Frontend.Declarations[a.Source.PackagePath] != "" {
		t.Fatal("partial registration", project, err)
	}
}

func TestUnsupportedClassAliases(t *testing.T) {
	h, _ := workflow(t)
	s := testExtension("example.org/a")
	s.Bindings = func() ixgo2.Bindings { t.Fatal("called an invalid adapter"); return nil }
	for _, alias := range []string{"_", "bad-name", "valid"} {
		if err := h.RegisterExtensions(s.As(alias)); err == nil {
			t.Error("accepted explicit alias", alias)
		}
		for _, file := range []string{"", "unknown.ext"} {
			if err := xgo.WithExtensions(file, s.As(alias))(&h); err == nil {
				t.Error("ignored alias", file, alias)
			}
		}
	}
	if err := xgo.WithExtensions("main.flow", s.As("_"))(&h); err == nil {
		t.Error("blank alias")
	}
}

func TestExtensionConflictOrder(t *testing.T) {
	for _, first := range []string{"", "a"} {
		h := xgo.Host{Bindings: ixgo2.Bindings{first: 1, "z": 2}}
		for range 16 {
			err := h.RegisterExtensions(staticExtension("lib", "package lib", ixgo2.Bindings{"z": 3, "new": 4, first: 5}))
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("binding %q", first)) ||
				len(h.Bindings) != 2 || h.Bindings[first] != 1 || h.Frontend.Declarations != nil {
				t.Fatal(err, h.Bindings)
			}
		}
		if err := h.RegisterExtensions(testExtension("lib")); err != nil {
			t.Fatal("a failed batch reserved the package", err)
		}
	}
}

func TestClassExtensionBatchUsesOneProject(t *testing.T) {
	base, project := workflow(t)
	calls := 0
	base.Frontend.LookupClass = func(ext string) (*modfile.Project, bool) {
		calls++
		return project, ext == ".flow" || ext == ".job"
	}
	a, b := testExtension("example.org/one"), testExtension("example.org/two")
	opt := xgo.WithExtensions("main.flow", a.As("left"), b.As("right"))
	for range 2 {
		next := base
		calls = 0
		if err := opt(&next); err != nil || calls != 1 {
			t.Fatalf("project lookup ran %d times for one batch: %v", calls, err)
		}
		p, _, err := next.Frontend.ClassInfo("Step.job")
		if err != nil || p == nil || len(p.Import) != 2 || p.Import[0].Name != "left" || p.Import[1].Name != "right" {
			t.Fatal("lost class import order", p, err)
		}
	}
	if len(project.Import) != 0 {
		t.Fatal("class imports leaked into the original project")
	}
}

func TestClassExtensionAtomic(t *testing.T) {
	base := xgo.Host{}
	base.Frontend.GoxMod = []byte("xgo 1.8.0\nproject main.flow Root example.org/base\nclass -embed *.job Work\n")
	spec := testExtension("example.org/a")
	h := base
	if err := xgo.WithExtensions("main.flow", spec.As("tools"))(&h); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ alias, path string }{
		{"other", spec.PackagePath}, {"tools", "example.org/b"}, {"bad-name", "example.org/c"}, {"empty", ""},
	} {
		if err := xgo.WithExtensions("main.flow", testExtension(tc.path).As(tc.alias))(&h); err == nil {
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
		if err := xgo.WithExtensions("main.flow", a.As(pair[0]))(&h); err != nil {
			t.Fatal(err)
		}
		second := b
		if pair[0] != "left" {
			second.Bindings = func() ixgo2.Bindings { t.Fatal("built conflicting extension"); return nil }
		}
		err := xgo.WithExtensions("Step.job", second.As(pair[1]))(&h)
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
	if err := xgo.WithExtensions("unknown.ext", a)(&h); err != nil || h.Frontend.Declarations[a.PackagePath] == "" {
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
	if err := h.RegisterExtensions(staticExtension(path, "package lib", ixgo2.Bindings{path + ".T.Read": method})); err == nil || len(h.Bindings) != 1 || len(h.Frontend.Declarations) != 0 {
		t.Fatal("alias collision committed", err)
	}
	if err := h.RegisterExtensions(staticExtension(path, "package lib", ixgo2.Bindings{path + ".(T).Read": method})); err == nil || len(h.Bindings) != 1 || len(h.Frontend.Declarations) != 0 {
		t.Fatal("two noncanonical spellings committed", err)
	}
	if err := h.RegisterExtensions(testExtension(path)); err == nil {
		t.Fatal("accepted a malformed method name in the base host")
	}
	delete(h.Bindings, "("+path+".T).Read")
	h.Bindings[path+".T.Read"] = method
	if err := h.RegisterExtensions(testExtension(path)); err != nil || h.Bindings[path+".T.Read"] == nil {
		t.Fatal("registration changed editable host keys", err)
	}
	h.Bindings[path+".(T).Read"] = method
	if err := h.RegisterExtensions(testExtension("other")); err == nil || len(h.Frontend.Declarations) != 1 {
		t.Fatal("ignored an edit to existing bindings", err)
	}
}

func TestExtensionOptionsSnapshot(t *testing.T) {
	base, _ := workflow(t)
	a, b := testExtension("example.org/one/v2"), testExtension("example.org/two")
	selected := []xgo.ExtensionSpec{a, b.As("other")}
	opt := xgo.WithExtensions("main.flow", selected...)
	clear(selected)
	for range 2 {
		h, err := base.With(opt)
		if err != nil {
			t.Fatal(err)
		}
		var got int
		h.Bindings["report"] = func(n int) { got = n }
		if _, err := h.Run(map[string][]byte{"main.flow": []byte("report lib.Double(10)+other.Double(11)")}); err != nil || got != 42 {
			t.Fatal(got, err)
		}
	}
	if b.Alias != "" {
		t.Fatal("mutated source spec")
	}
	a.Bindings = func() ixgo2.Bindings { t.Fatal("ran binding factory before validating imports"); return nil }
	if err := xgo.WithExtensions("main.flow", a, b)(&base); err == nil {
		t.Fatal("accepted duplicate class import")
	}
}
