package fsys

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckOutputsDetectsInputAndDuplicatePaths(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.go")
	if err := os.WriteFile(input, []byte("package main"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := CheckOutputs([]string{input}, input); err == nil {
		t.Fatal("accepted output that overwrites an input")
	}
	path := filepath.Join(dir, "image.bin")
	if err := CheckOutputs(nil, path, path); err == nil {
		t.Fatal("accepted duplicate outputs")
	}
}

func TestGuardOutputsBlocksProjectInputs(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main"), 0600); err != nil {
		t.Fatal(err)
	}
	root := os.DirFS(dir)
	guarded, err := GuardOutputs(root, filepath.Join(dir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := guarded.Open("main.go"); err == nil {
		t.Fatal("guard allowed an output to overwrite an input")
	}
	if _, err := GuardOutputs(root, ""); err != nil || guarded == nil {
		t.Fatalf("empty outputs: %v", err)
	}
}

func TestOutputsWithMissingParents(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "new", "a", "out.go")
	b := filepath.Join(dir, "new", "b", "out.go")
	if err := CheckOutputs(nil, a, b); err != nil {
		t.Fatal(err)
	}
	if err := CheckOutputs(nil, a, b, a); err == nil {
		t.Fatal("accepted duplicate output in a new directory")
	}
	if _, err := os.Stat(filepath.Join(dir, "new")); !os.IsNotExist(err) {
		t.Fatalf("unexpected directory after preflight: %v", err)
	}
}
