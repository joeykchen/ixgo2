package fsys

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// CheckOutputs checks that nonempty output paths are distinct from each
// other and from the named input files. Empty optional paths are ignored.
func CheckOutputs(inputs []string, paths ...string) error {
	files, err := outputFiles(paths...)
	if err != nil || len(files) == 0 {
		return err
	}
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
	return WritePlanForTarget(path, image, linked, host, compiler.Target{})
}

// WritePlanForTarget records the script build target in the JSON plan.
func WritePlanForTarget(path, image string, linked *ixgo2.Program, host string, target compiler.Target) error {
	platform, err := target.Resolve()
	if err != nil {
		return err
	}
	plan, err := ixgo2.SnapshotPlan(linked, host)
	if err != nil {
		return err
	}
	plan.Target = platform.GOOS + "/" + platform.GOARCH
	data, err := json.Marshal(plan)
	if err != nil {
		return err
	}

	// Two absent names can alias through filesystem-specific case folding
	// or normalization. Reserve the report, then compare actual file IDs
	// before truncating anything. Remove only a file created by this call.
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		if _, err := outputFiles(path, image); err != nil {
			return err
		}
		return os.WriteFile(path, data, 0600)
	}
	filename, err := missingPath(path)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filename, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err := outputFiles(filename, image); err != nil {
		return errors.Join(err, f.Close(), os.Remove(filename))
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

func outputFiles(paths ...string) (fileSet, error) {
	// Existing outputs are identified by file, new ones by parent and name.
	// Keep the original paths: cleaning "link/.." can change its destination.
	seen := make(map[string]fileSet)
	for _, path := range paths {
		if path == "" {
			continue
		}
		name, info, err := outputIdentity(path)
		if err != nil {
			return nil, err
		}
		if seen[name].contains(info) {
			return nil, fmt.Errorf("duplicate output %q", path)
		}
		seen[name] = append(seen[name], info)
	}
	return seen[""], nil
}

func outputIdentity(path string) (string, fs.FileInfo, error) {
	info, err := os.Stat(path)
	if !errors.Is(err, fs.ErrNotExist) {
		if err == nil && info.IsDir() {
			err = fmt.Errorf("output %q is a directory", path)
		}
		return "", info, err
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
