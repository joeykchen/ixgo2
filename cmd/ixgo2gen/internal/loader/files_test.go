package loader

import (
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/sourcefs"
)

func TestSourceIsolation(t *testing.T) {
	i := New(sourcefs.Context{})
	for _, path := range []string{"first", "second"} {
		i.Dirs[path] = fstest.MapFS{"api.go": {Data: []byte("package " + path)}}
		got, err := i.Source(path, "api.go", "")
		if err != nil || got.Tree.Name.Name != path {
			t.Fatalf("%s: %+v %v", path, got, err)
		}
	}
}

func TestOptionalScan(t *testing.T) {
	i := New(sourcefs.Context{})
	i.Dirs["test"] = fstest.MapFS{"plain.go": {Data: []byte("broken syntax")}}
	for range 2 {
		if f, err := i.Source("test", "plain.go", "//hint:"); err != nil || f.Tree != nil {
			t.Fatalf("optional scan parsed unrelated source: %v", err)
		}
		if _, err := i.Source("test", "plain.go", ""); err == nil {
			t.Error("missing parse error")
		}
		if _, err := i.Source("test", "missing.go", "//hint:"); err == nil {
			t.Error("missing read error")
		}
	}
}
