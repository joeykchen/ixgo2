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
// Mode applies only when creating the file and defaults to 0600.
type Output struct {
	Path string
	Data []byte
	Mode fs.FileMode

	// Prepare can supply Data once all output identities are known, before
	// anything is written. Use it instead of Data for a derived file.
	Prepare func() ([]byte, error)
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
	return Output{Path: path, Data: data}, err
}

// Open existing files without truncating them. Follow dangling links only
// for creation so rollback removes the target, never the original link.
func (file Output) open() (*os.File, bool, error) {
	f, err := os.OpenFile(file.Path, os.O_WRONLY, 0)
	if !errors.Is(err, fs.ErrNotExist) {
		return f, false, err
	}
	dest, err := missingPath(file.Path)
	if err != nil {
		return nil, false, err
	}
	f, err = os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, cmp.Or(file.Mode, 0600))
	return f, true, err
}

// WriteOutputs checks all destination identities before replacing any content.
// Use GuardOutputs or CheckOutputs first to protect compilation inputs.
// The caller must keep paths stable. Writes are not an atomic transaction.
func WriteOutputs(files ...Output) (err error) {
	type pending struct {
		*os.File
		Output
		created bool
	}
	writes := make([]pending, 0, len(files))
	complete := false
	defer func() {
		for _, w := range writes {
			if e := w.Close(); e != nil {
				err = errors.Join(err, e)
			}
		}
		if !complete || err != nil {
			for _, w := range writes {
				if w.created {
					if e := os.Remove(w.Name()); e != nil {
						err = errors.Join(err, e)
					}
				}
			}
		}
	}()

	// Even names that differ by case or normalization now have file IDs.
	var seen fileSet
	for _, file := range files {
		if file.Path == "" {
			continue
		}
		if file.Prepare != nil && file.Data != nil {
			return fmt.Errorf("output %q has both Data and Prepare", file.Path)
		}
		f, created, err := file.open()
		if err != nil {
			return err
		}
		writes = append(writes, pending{f, file, created})
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if seen.contains(info) {
			return fmt.Errorf("duplicate output %q", file.Path)
		}
		seen = append(seen, info)
	}
	for i, w := range writes {
		if w.Prepare != nil {
			data, err := w.Prepare()
			if err != nil {
				return err
			}
			writes[i].Data = data
		}
	}
	for _, w := range writes {
		if !w.created {
			if err := w.Truncate(0); err != nil {
				return err
			}
		}
		if _, err := w.Write(w.Data); err != nil {
			return err
		}
	}
	complete = true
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
			return "", nil, fmt.Errorf("output %q is a directory", path)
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
// Stat or OpenFile has already rejected link cycles and non-directory parents.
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
