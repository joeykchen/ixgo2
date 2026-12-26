package xgo_test

import (
	"bytes"
	"fmt"
	"go/types"
	"strings"
	"testing"
	"time"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestHostExportCache(t *testing.T) {
	h, project := workflow(t)
	h = h.WithClasses(func(*xgo.Classes) (string, error) { return "", nil })
	var framework *types.Package
	h.OnSource = func(src *xgofront.Source, _ *types.Info) error {
		pkg, err := src.Imports.Import(project.PkgPaths[0])
		if err != nil {
			return err
		}
		if framework != nil && pkg != framework {
			t.Error("class host decoded the same framework twice")
		}
		framework = pkg
		return nil
	}
	var got string
	h.Bindings["record"] = func(n int) { got += string(rune(n)) }
	other := h.Clone()
	other.Bindings["record"] = func(s string) { got += s }
	for _, tc := range []struct {
		host   xgo.Host
		script string
	}{
		{h, "record 65"}, {other, `record "B"`}, {h, "record 67"},
	} {
		checkMain(t)(tc.host.Compile(map[string][]byte{"main.flow": []byte(tc.script)}))
	}
	if got != "ABC" {
		t.Fatalf("bound functions crossed hosts: %q", got)
	}
}

func TestHostExportCacheReleasesBackend(t *testing.T) {
	h := (xgo.Host{Bindings: ixgo2.Bindings{
		"example/lib": ixgo2.SourcePackage{"lib.go": "package lib; func F() {}"},
	}}).WithLifecycle(xgo.ClassLifecycle{})
	t.Run("source", func(t *testing.T) { checkBackendRelease(t, h) })
	h.AddPackage("example/lib", "package lib; func F()", nil)
	t.Run("declaration", func(t *testing.T) { checkBackendRelease(t, h) })
}

func checkBackendRelease(t *testing.T, h xgo.Host) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	h.Options.CheckSource = func(pkg *types.Package) error {
		if pkg.Path() == "example/lib" {
			entered <- struct{}{}
			<-release
		}
		return nil
	}
	files := map[string][]byte{"main.xgo": []byte("import \"example/lib\"\nlib.F()")}
	done := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := h.Compile(files)
			done <- err
		}()
	}
	for range 2 {
		select {
		case <-entered:
		case err := <-done:
			close(release)
			t.Fatal("did not check source", err)
		case <-time.After(5 * time.Second):
			close(release)
			t.Fatal("backend retained the export cache lock")
		}
	}
	close(release)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestClassHostDeclarationChanges(t *testing.T) {
	h := (xgo.Host{}).WithLifecycle(xgo.ClassLifecycle{})
	const path = "example/lib"
	const api = "package lib; const N = 1"
	h.AddPackage(path, api, ixgo2.Bindings{path: ixgo2.SourcePackage{"lib.go": api}})
	files := map[string][]byte{"main.xgo": []byte("import \"example/lib\"\nif lib.N != 1 {panic(lib.N)}")}
	checkMain(t)(h.Compile(files))
	changed := h.Clone()
	changed.Frontend.Declarations[path] = "package lib; const N = 2"
	if _, err := changed.Compile(files); err == nil || !strings.Contains(err.Error(), "declaration") {
		t.Fatalf("accepted changed declaration: %v", err)
	}
	checkMain(t)(h.Compile(files))
}

func TestSourceDependencyImages(t *testing.T) {
	const path = "example/source"
	lib := ixgo2.SourcePackage{"lib.go": "package source; const Offset = 40; func Add(x int) int{return Offset+x}"}
	h := (xgo.Host{Bindings: ixgo2.Bindings{path: lib}}).WithLifecycle(xgo.ClassLifecycle{})
	compile := func(delta, want int) []byte {
		t.Helper()
		files := map[string][]byte{"main.xgo": fmt.Appendf(nil, "import %q\nfunc Run() int { return source.Add(%d) }", path, delta)}
		p, err := h.Compile(files)
		if err != nil {
			t.Fatal(err)
		}
		if got := ixgotest.Run(t, p, "Run").Int(); got != want {
			t.Fatalf("got %d, want %d", got, want)
		}
		return ixgotest.Marshal(t, p)
	}
	first := compile(2, 42)
	compile(12345, 12385)
	if !bytes.Equal(first, compile(2, 42)) {
		t.Fatal("dependency reuse changed bytecode")
	}
	lib["lib.go"] = "package source; const Offset = 1; func Add(x int) int{return Offset-x}"
	compile(2, -1)
}

// Each edit changes only the entry file. Measure the serialized frontend
// separately from full compilation, which also emits fresh VM code.
func BenchmarkSourceDependencies(b *testing.B) {
	const n = 8
	h := (xgo.Host{Bindings: make(ixgo2.Bindings)}).WithLifecycle(xgo.ClassLifecycle{})
	var imports, calls strings.Builder
	for i := range n {
		path := fmt.Sprintf("example/pkg%d", i)
		fmt.Fprintf(&imports, "import %q\n", path)
		fmt.Fprintf(&calls, "+pkg%d.Inc(x)", i)
		var code strings.Builder
		fmt.Fprintf(&code, "package pkg%d\n", i)
		if i > 0 {
			fmt.Fprintf(&code, "import \"example/pkg%d\"\n type Previous = pkg%d.Number\n", i-1, i-1)
		}
		code.WriteString("type Number struct{ Value int }\nfunc Inc(x int) int {return x+1}\n")
		for j := range 8 {
			fmt.Fprintf(&code, "func (n Number) Add%d(x int) int {return n.Value+x+%d}\n", j, j)
		}
		h.Bindings[path] = ixgo2.SourcePackage{"api.go": code.String()}
	}
	var edits [2]map[string][]byte
	for i := range edits {
		edits[i] = map[string][]byte{"main.xgo": fmt.Appendf(nil, "%sfunc Run(x int) int { return %d%s }", imports.String(), i, calls.String())}
	}
	nextEdit := func() map[string][]byte {
		edits[0], edits[1] = edits[1], edits[0]
		return edits[0]
	}
	cfg, err := h.FrontendConfig()
	if err != nil {
		b.Fatal(err)
	}
	b.Run("frontend", func(b *testing.B) {
		var cache xgofront.ExportCache
		b.ReportAllocs()
		for b.Loop() {
			if err := cache.WithAST(cfg, nextEdit(), func(*xgofront.Source) error { return nil }); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("compile", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := h.Compile(nextEdit()); err != nil {
				b.Fatal(err)
			}
		}
	})
}
