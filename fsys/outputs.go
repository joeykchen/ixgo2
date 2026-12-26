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

// WritePlan writes the linked program's JSON report before publishing image.
// Use GuardOutputs or CheckOutputs first to protect compilation inputs.
func WritePlan(path, image string, linked *ixgo2.Program, host string) error {
	plan, err := ixgo2.SnapshotPlan(linked, host)
	if err != nil {
		return err
	}
	data, err := json.Marshal(plan)
	if err != nil {
		return err
	}

	// Two absent names can alias through filesystem-specific case folding
	// or normalization. Reserve the report, then compare actual file IDs
	// before truncating anything. Remove only a file created by this call.
	_, exists, err := outputStat(path)
	if err != nil {
		return err
	}
	target, create := path, !exists
	if create {
		target, err = missingPath(path)
		if err != nil {
			return err
		}
	}
	return writePlanFile(target, image, data, create)
}

func writePlanFile(path, image string, data []byte, create bool) error {
	if !create {
		if err := checkOutputPair(path, image); err != nil {
			return err
		}
		return os.WriteFile(path, data, 0600)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err := checkOutputPair(path, image); err != nil {
		return errors.Join(err, f.Close(), os.Remove(path))
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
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

func checkOutputPair(path, image string) error {
	_, err := outputFiles(path, image)
	return err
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
