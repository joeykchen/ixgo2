//go:build !wasm

package sourcefs

import (
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/buildcfg"
)

func TestGoList(t *testing.T) {
	root := t.TempDir()
	files := fstest.MapFS{
		"go.mod":             {Data: []byte("module app.test\ngo 1.26\n")},
		"keep.go":            {Data: []byte("package app\n// import \"C\"\nconst C = \"C\"")},
		"portable.go":        {Data: []byte("//go:build !cgo\n\npackage app")},
		"tagged.go":          {Data: []byte("//go:build cgo\n\ninvalid")},
		"native.go":          {Data: []byte("package app\nimport \"C\"\ninvalid body")},
		"raw.go":             {Data: []byte("package app\nimport `C`")},
		"escaped.go":         {Data: []byte("package app\nimport \"\\x43\"")},
		"nested/go.mod":      {Data: []byte("module app.test/nested\ngo 1.26\n")},
		"nested/pkg/main.go": {Data: []byte("package pkg")},
	}
	if err := os.CopyFS(root, files); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "list", "-f", `{{.ImportPath}} {{join .GoFiles " "}}`, "./...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off", "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %s %v", out, err)
	}
	ctx, err := NewContext(buildcfg.Target{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	selected, err := ReadPackage[string](ctx, files, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	got := "app.test " + strings.Join(slices.Sorted(maps.Keys(selected)), " ")
	if dir, err := LocalDir(files, "app.test", "app.test/nested/pkg"); err != nil || dir != nil {
		t.Fatalf("unexpected nested package: %v, %v", dir, err)
	}
	if want := strings.TrimSpace(string(out)); got != want {
		t.Fatalf("selected %q, go list selected %q", got, want)
	}
}
