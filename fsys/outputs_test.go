package fsys

import (
	"os"
	"path/filepath"
	"strings"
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

func TestWriteOutputsCreatesAndReplaces(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	write := func(data string) error { return WriteOutputs(Output{Path: path, Data: []byte(data), Mode: 0600}) }
	if err := write("first"); err != nil {
		t.Fatal(err)
	}
	if err := write("x"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "x" {
		t.Fatalf("plan = %q", data)
	}
}

func TestWriteOutputsRollback(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing")
	fresh := filepath.Join(dir, "fresh")
	if err := os.WriteFile(existing, []byte("prior"), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, path string) {
		t.Helper()
		err := WriteOutputs(Output{Path: existing, Data: []byte("changed")}, Output{}, Output{Path: path, Data: []byte("new")}, Output{Path: fresh})
		if err == nil || !strings.Contains(err.Error(), "duplicate output") {
			t.Fatal(err)
		}
		if _, err := os.Stat(fresh); !os.IsNotExist(err) {
			t.Fatalf("left new file after conflict: %v", err)
		}
		if data, err := os.ReadFile(existing); err != nil || string(data) != "prior" {
			t.Fatal(string(data), err)
		}
	}
	check(t, fresh)
	t.Run("dangling", func(t *testing.T) {
		link := filepath.Join(dir, "link")
		if err := os.Symlink("fresh", link); err != nil {
			t.Skip(err)
		}
		check(t, link)
		if got, err := os.Readlink(link); err != nil || got != "fresh" {
			t.Fatal(got, err)
		}
	})
}

func TestPrepareBeforeReplacingOutputs(t *testing.T) {
	dir := t.TempDir()
	old := Output{Path: filepath.Join(dir, "old"), Data: []byte("replace")}
	fresh := Output{Path: filepath.Join(dir, "fresh")}
	if err := os.WriteFile(old.Path, []byte("prior"), 0600); err != nil {
		t.Fatal(err)
	}
	conflict := old
	conflict.Prepare = func() ([]byte, error) {
		t.Fatal("ambiguous data supplier called")
		return nil, nil
	}
	if err := WriteOutputs(fresh, conflict); err == nil {
		t.Fatal("accepted both Data and Prepare")
	}
	if _, err := os.Stat(fresh.Path); !os.IsNotExist(err) {
		t.Fatal("left a reservation", err)
	}
	for _, crash := range []bool{false, true} {
		fresh.Prepare = func() ([]byte, error) {
			if _, err := os.Stat(fresh.Path); err != nil {
				t.Fatal(err)
			}
			if crash {
				panic("stopped")
			}
			return nil, os.ErrInvalid
		}
		func() {
			defer func() {
				if v := recover(); crash && v != "stopped" || !crash && v != nil {
					t.Fatal(v)
				}
			}()
			if err := WriteOutputs(old, fresh); err != os.ErrInvalid {
				t.Fatal(err)
			}
		}()
		if _, err := os.Stat(fresh.Path); !os.IsNotExist(err) {
			t.Fatal("left a reservation", err)
		}
		if data, err := os.ReadFile(old.Path); err != nil || string(data) != "prior" {
			t.Fatal(string(data), err)
		}
	}
}
