package xgo_test

import (
	"go/types"
	"testing"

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
