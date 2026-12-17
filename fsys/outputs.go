package fsys

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// GuardOutputs checks that nonempty output paths are distinct and returns
// a view of a disk-backed project that rejects opening any of them as inputs.
// This lets the compiler choose sources, imports and embedded files as usual.
func GuardOutputs(root fs.FS, paths ...string) (fs.FS, error) {
	seen := make(map[string]bool)
	guard := guardedFS{FS: root}
	for _, path := range paths {
		if path == "" {
			continue
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(abs)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if seen[abs] || guard.contains(info) {
			return nil, fmt.Errorf("duplicate output %q", path)
		}
		seen[abs] = true
		if info != nil {
			guard.files = append(guard.files, info)
		}
	}
	if len(guard.files) == 0 {
		return root, nil
	}
	return guard, nil
}

type guardedFS struct {
	fs.FS
	files []os.FileInfo
}

func (g guardedFS) contains(info os.FileInfo) bool {
	for _, file := range g.files {
		if os.SameFile(file, info) {
			return true
		}
	}
	return false
}

func (g guardedFS) Open(name string) (fs.File, error) {
	info, err := fs.Stat(g.FS, name)
	if err != nil {
		return nil, err
	}
	if g.contains(info) {
		return nil, fmt.Errorf("output would overwrite project input %q", name)
	}
	return g.FS.Open(name)
}
