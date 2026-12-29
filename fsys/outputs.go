package fsys

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// CheckOutputs checks that nonempty output paths are distinct from each
// other and from the named input files. Empty optional paths are ignored.
func CheckOutputs(inputs []string, paths ...string) error {
	files, err := outputFiles(paths...)
	if err != nil || len(files) == 0 {
		return err
	}
	return files.conflicts(inputs)
}

func (files fileSet) conflicts(inputs []string) error {
	for _, path := range inputs {
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if files.contains(info) {
			return fmt.Errorf("output would overwrite input %q", path)
		}
	}
	return nil
}

// GuardOutputs performs the same checks as CheckOutputs for a disk-backed
// project. The compiler chooses the sources, imports and assets to open.
func GuardOutputs(root fs.FS, paths ...string) (fs.FS, error) {
	files, err := outputFiles(paths...)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return root, nil
	}
	return guardedFS{root, files}, nil
}

// Output describes one file. An empty Path omits an optional output.
// Mode applies only when creating the file.
type Output struct {
	Path string
	Data []byte
	Mode fs.FileMode
}

// PlanOutput prepares an optional diagnostic plan for WriteOutputs.
func PlanOutput(path string, linked *ixgo2.Program, host string) (Output, error) {
	if path == "" {
		return Output{}, nil
	}
	plan, err := ixgo2.SnapshotPlan(linked, host)
	if err != nil {
		return Output{}, err
	}
	data, err := json.Marshal(plan)
	return Output{Path: path, Data: data, Mode: 0600}, err
}

// WriteOutputs checks all destination identities before replacing any content.
// Use GuardOutputs or CheckOutputs first to protect compilation inputs.
// The caller must keep paths stable. Writes are not an atomic transaction.
func WriteOutputs(files ...Output) (err error) {
	// Reserve missing files so aliases through case folding, normalization
	// or dangling links have real file IDs. Never remove an existing file.
	var created []string
	defer func() {
		if err != nil {
			for _, path := range created {
				err = errors.Join(err, os.Remove(path))
			}
		}
	}()
	paths := make([]string, 0, len(files))
	for _, file := range files {
		if file.Path == "" {
			continue
		}
		paths = append(paths, file.Path)
		if _, exists, err := outputStat(file.Path); err != nil {
			return err
		} else if exists {
			continue
		}
		dest, err := missingPath(file.Path)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, file.Mode)
		if err != nil {
			return err
		}
		created = append(created, dest)
		if err := f.Close(); err != nil {
			return err
		}
	}
	if _, err := outputFiles(paths...); err != nil {
		return err
	}
	for _, file := range files {
		if file.Path != "" {
			if err := os.WriteFile(file.Path, file.Data, file.Mode); err != nil {
				return err
			}
		}
	}
	return nil
}

type fileSet []fs.FileInfo

func (files fileSet) contains(info fs.FileInfo) bool {
	for _, file := range files {
		if os.SameFile(file, info) {
			return true
		}
	}
	return false
}

func outputStat(path string) (fs.FileInfo, bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return info, true, err
}

func outputFiles(paths ...string) (fileSet, error) {
	// Existing outputs are identified by file, new ones by parent and name.
	// Keep the original paths: cleaning "link/.." can change its destination.
	seen := outputIndex{}
	for _, path := range paths {
		if path == "" {
			continue
		}
		if err := seen.add(path); err != nil {
			return nil, err
		}
	}
	return seen.existing(), nil
}

type outputIndex map[string]fileSet

func (s outputIndex) add(path string) error {
	name, info, err := outputIdentity(path)
	if err != nil {
		return err
	}
	if s[name].contains(info) {
		return fmt.Errorf("duplicate output %q", path)
	}
	s[name] = append(s[name], info)
	return nil
}

func (s outputIndex) existing() fileSet { return s[""] }

func outputIdentity(path string) (string, fs.FileInfo, error) {
	info, exists, err := outputStat(path)
	if err != nil {
		return "", info, err
	}
	if exists {
		if info.IsDir() {
			return "", info, fmt.Errorf("output %q is a directory", path)
		}
		return "", info, nil
	}
	target, err := missingPath(path)
	if err != nil {
		return "", nil, err
	}
	dir, name := filepath.Split(target)
	parent, err := os.Stat(cmp.Or(dir, "."))
	return name, parent, err
}

// Follow a dangling link to the path that WriteFile would create.
// Stat has already rejected link cycles and non-directory parents.
func missingPath(path string) (string, error) {
	for {
		dir, _ := filepath.Split(path)
		target, err := os.Readlink(path)
		if errors.Is(err, fs.ErrNotExist) {
			return path, nil
		}
		if err != nil {
			return "", err
		}
		path = target
		if !filepath.IsAbs(target) {
			path = dir + target
		}
	}
}

type guardedFS struct {
	fs.FS
	files fileSet
}

func (g guardedFS) Open(name string) (fs.File, error) {
	info, err := fs.Stat(g.FS, name)
	if err != nil {
		return nil, err
	}
	if g.files.contains(info) {
		return nil, fmt.Errorf("output would overwrite project input %q", name)
	}
	return g.FS.Open(name)
}
