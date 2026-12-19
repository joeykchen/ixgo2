package storage

import (
	"errors"
	"io/fs"
	"path"
)

// EmbeddedFS is an immutable file tree shared by all program instances.
// Files holds the original contents. Only the directory index is derived.
type EmbeddedFS struct {
	Files map[string]string
	dirs  map[string]bool
}

// NewEmbeddedFS takes ownership of files. Names are valid relative FS paths.
func NewEmbeddedFS(files map[string]string) *EmbeddedFS {
	dirs := map[string]bool{".": true}
	for name := range files {
		for dir := path.Dir(name); !dirs[dir]; dir = path.Dir(dir) {
			dirs[dir] = true
		}
	}
	return &EmbeddedFS{files, dirs}
}

func (t *EmbeddedFS) IsDir(name string) bool {
	return name == "." || t != nil && t.dirs[name]
}

// ReadFile returns a fresh, non-nil byte slice even for an empty file.
func (t *EmbeddedFS) ReadFile(name string) ([]byte, error) {
	if t != nil {
		if data, ok := t.Files[name]; ok {
			return []byte(data), nil
		}
	}
	if t.IsDir(name) {
		return nil, &fs.PathError{Op: "read", Path: name, Err: errors.New("is a directory")}
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}
