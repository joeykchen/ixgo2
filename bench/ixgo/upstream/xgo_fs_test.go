package upstream

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/goplus/ixgo"
	"github.com/goplus/ixgo/xgobuild"
	"github.com/goplus/xgo/parser/fsx"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestReplayXGoFS(t *testing.T) {
	name, data := directoryScript(t)
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	ctx := ixgo.NewContext(0)
	c := xgobuild.NewContext(ctx)
	cfg := xgofront.Config{}
	src, err := xgobuild.BuildDir(ctx, dir)
	if err != nil || len(src) == 0 {
		t.Fatal(err)
	}
	fsdata, err := xgobuild.BuildFSDir(ctx, fsx.Local, dir)
	if err != nil || !bytes.Equal(src, fsdata) {
		t.Fatalf("BuildFSDir: %q / %q %v", src, fsdata, err)
	}
	ref, err := c.ParseDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	chosen, err := c.ParseFiles([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		ref   *xgobuild.Package
		names []string
	}{
		{"directory", ref, nil}, {"selected", chosen, []string{name}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want, err := tc.ref.ToSource()
			if err != nil {
				t.Fatal(err)
			}
			// ixgo uses absolute disk paths, fs.FS names are relative to its root.
			want = bytes.ReplaceAll(want, []byte("//line "+path+":"), []byte("//line "+name+":"))
			for _, root := range []fs.FS{os.DirFS(dir), fstest.MapFS{name: {Data: data}}} {
				p, err := cfg.ParseFS(root, tc.names...)
				if err != nil {
					t.Fatal(err)
				}
				got, err := p.ToSource()
				if err != nil || !bytes.Equal(want, got) {
					t.Fatalf("%T: %q / %q %v", root, want, got, err)
				}
			}
		})
	}
	missing := filepath.Join(dir, "missing")
	if _, err := xgobuild.BuildDir(ctx, missing); err == nil {
		t.Fatal("BuildDir missing")
	}
	if _, err := xgobuild.BuildFSDir(ctx, fsx.Local, missing); err == nil {
		t.Fatal("BuildFSDir missing")
	}
	if _, err := c.ParseDir(missing); err == nil {
		t.Fatal("ParseDir missing")
	}
	if _, err := c.ParseFiles([]string{missing + ".xgo"}); err == nil {
		t.Fatal("ParseFiles missing")
	}
	if p, err := cfg.ParseFS(os.DirFS(missing)); p != nil || err == nil {
		t.Fatal(p, err)
	}
	if p, err := cfg.ParseFS(os.DirFS(dir), "missing.xgo"); p != nil || err == nil {
		t.Fatal(p, err)
	}
}
