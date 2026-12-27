package bundle_test

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/runtime/bundle"
)

func TestReader(t *testing.T) {
	image := &fstest.MapFile{Data: []byte("data")}
	manifest := &fstest.MapFile{Data: []byte(`"report"`)}
	dangling := &fstest.MapFile{Mode: fs.ModeSymlink, Data: []byte("missing")}
	rejected := &fs.PathError{Op: "link", Path: "dependency", Err: fs.ErrNotExist}
	const bin, meta = "app.bin", "meta/title.json"
	r := bundle.NewJSONReader(func(image []byte, title string) (string, error) {
		if title != "report" {
			return "", rejected
		}
		return title + ":" + string(image), nil
	})
	dir := fstest.MapFS{bin: image, meta: manifest}
	if got, err := r.Open(dir, bin, meta); err != nil || got != "report:data" {
		t.Fatal(got, err)
	}
	bare := fstest.MapFS{bin: image}
	if _, err := r.Open(bare, bin, meta); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("accepted bare image by default", err)
	}
	r.OpenSource = func(fs.FS) (string, error) { return "source", nil }
	if _, err := r.Open(bare, bin, meta); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("compiled with an incomplete publication", err)
	}
	r.LoadBytecode = func(image []byte) (string, error) { return "legacy:" + string(image), nil }
	for _, tc := range []struct {
		files fstest.MapFS
		want  string
	}{
		{dir, "report:data"}, {bare, "legacy:data"}, {fstest.MapFS{}, "source"},
	} {
		if got, err := r.Open(tc.files, bin, meta); err != nil || got != tc.want {
			t.Fatalf("got %q, %v, want %q", got, err, tc.want)
		}
	}
	for _, files := range []fstest.MapFS{
		{meta: manifest}, {bin: dangling}, {bin: image, meta: dangling},
	} {
		if _, err := r.Open(files, bin, meta); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("ignored a broken publication", files, err)
		}
	}
	for _, path := range []string{bin, meta} {
		if _, err := r.Open(unreadable{fstest.MapFS{}, path}, bin, meta); !errors.Is(err, fs.ErrPermission) {
			t.Fatal("ignored lookup failure", path, err)
		}
	}
	dir[meta] = &fstest.MapFile{}
	if _, err := r.Open(dir, bin, meta); err == nil || !strings.Contains(err.Error(), "manifest") {
		t.Fatal("expected an error identifying malformed JSON", err)
	}
	dir[meta].Data = []byte(`"other"`)
	if _, err := r.Open(dir, bin, meta); !errors.Is(err, rejected) {
		t.Fatal("ignored a link error", err)
	}
}

type unreadable struct {
	fstest.MapFS
	path string
}

func (d unreadable) Lstat(name string) (fs.FileInfo, error) {
	if name == d.path {
		return nil, fs.ErrPermission
	}
	return d.MapFS.Lstat(name)
}

func TestReaderCustomFormat(t *testing.T) {
	r := bundle.Reader[int]{
		Load: func(dir fs.FS, image, index []byte) (int, error) {
			part, err := fs.ReadFile(dir, string(index))
			return len(image) + len(part), err
		},
	}
	files := fstest.MapFS{
		"bin": {Data: []byte("ab")}, "index": {Data: []byte("part")}, "part": {Data: []byte("cde")},
	}
	if got, err := r.Open(files, "bin", "index"); err != nil || got != 5 {
		t.Fatal(got, err)
	}
	if _, err := r.Open(nil, "bin", "index"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatal("nil filesystem", err)
	}
	for _, bad := range []string{"", ".", "bin", "../file"} {
		if _, err := r.Open(files, "bin", bad); !errors.Is(err, fs.ErrInvalid) {
			t.Fatal(bad, err)
		}
	}
	if _, err := bundle.NewJSONReader[int, int](nil).Open(files, "bin", "index"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatal("nil linker", err)
	}
}
