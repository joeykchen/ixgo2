package xgo_test

import (
	"go/types"
	"testing"
	"time"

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
