package sourcefs

import (
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestReadDirUsesOneSelectionPath(t *testing.T) {
	dir := fstest.MapFS{
		"keep.go":   {Data: []byte("package p")},
		"skip.go":   {Data: []byte("package p")},
		"note.txt":  {Data: []byte("ignored")},
		"folder.go": {Mode: fs.ModeDir},
	}
	files, err := ReadDir[[]byte](dir, func(name string) bool { return name == "keep.go" }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || string(files["keep.go"]) != "package p" {
		t.Fatalf("selected files = %#v", files)
	}
}
