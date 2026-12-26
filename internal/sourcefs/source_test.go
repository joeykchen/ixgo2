package sourcefs

import (
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/buildcfg"
)

func TestLoadLocalSelectsBuildableFiles(t *testing.T) {
	root := fstest.MapFS{
		"go.mod":        {Data: []byte("module example.test\n")},
		"pkg/main.go":   {Data: []byte("package pkg")},
		"pkg/other.txt": {Data: []byte("ignored")},
	}
	ctx, err := NewContext(buildcfg.Target{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	files, dir, err := ctx.LoadLocal(root, "example.test", "example.test/pkg", nil)
	if err != nil {
		t.Fatal(err)
	}
	if dir == nil || string(files["main.go"]) != "package pkg" || len(files) != 1 {
		t.Fatalf("loaded files = %#v, dir = %v", files, dir)
	}
	files, dir, err = ctx.LoadLocal(root, "example.test", "other.test/pkg", nil)
	if err != nil || files != nil || dir != nil {
		t.Fatalf("external import = %#v, %v, %v", files, dir, err)
	}
}
