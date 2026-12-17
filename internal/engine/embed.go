package engine

import (
	"errors"
	"io/fs"
	"path"
)

// Keep only immutable contents in the program. Each instance owns any
// mutable slice, including a non-nil slice for an empty file.
type EmbeddedFile struct {
	Target Variable
	Data   string
	Tree   *embeddedTree
}

// Copies of an FS share a comparable, immutable snapshot.
type embeddedTree struct {
	files map[string]string
	dirs  map[string]bool
}

func readEmbeddedFile(r []Slot, d, x, y Reg) {
	tree, _ := r[x].X.(*embeddedTree)
	name := r[y].Text
	if tree == nil {
		tree = &embeddedTree{}
	}
	switch data, ok := tree.files[name]; {
	case ok:
		r[d], r[d+1] = Slot{X: []byte(data)}, Slot{}
	case name == "." || tree.dirs[name]:
		r[d], r[d+1] = Slot{}, Slot{X: &fs.PathError{Op: "read", Path: name, Err: errors.New("is a directory")}}
	default:
		r[d], r[d+1] = Slot{}, Slot{X: &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}}
	}
}

func NewEmbeddedTree(files map[string]string) *embeddedTree {
	tree := &embeddedTree{files: files, dirs: map[string]bool{".": true}}
	for name := range files {
		for dir := path.Dir(name); !tree.dirs[dir]; dir = path.Dir(dir) {
			tree.dirs[dir] = true
		}
	}
	return tree
}
