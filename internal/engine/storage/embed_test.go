package storage

import (
	"errors"
	"io/fs"
	"testing"
)

func TestEmbeddedFS(t *testing.T) {
	tree := NewEmbeddedFS(map[string]string{"a/b/c": "xyz", "empty": ""})
	b, err := tree.ReadFile("a/b/c")
	if err != nil || string(b) != "xyz" {
		t.Fatal(b, err)
	}
	b[0] = '!'
	if again, err := tree.ReadFile("a/b/c"); err != nil || string(again) != "xyz" {
		t.Fatal(again, err)
	}
	if empty, err := tree.ReadFile("empty"); err != nil || empty == nil || len(empty) != 0 {
		t.Fatal(empty, err)
	}
	for _, dir := range []string{".", "a", "a/b"} {
		if _, err := tree.ReadFile(dir); err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Fatal(dir, err)
		}
	}
	for _, tree := range []*EmbeddedFS{tree, nil} {
		if data, err := tree.ReadFile("absent"); data != nil || !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(data, err)
		}
	}
}
