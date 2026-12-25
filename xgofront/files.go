package xgofront

import (
	"fmt"
	"io/fs"

	"github.com/goplus/xgo/parser"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
)

// ParseFS lowers a package from the root of dir. With no names it reads
// all eligible files. Explicit names must refer to regular source files.
func (c Config) ParseFS(dir fs.FS, names ...string) (out *Package, err error) {
	defer recoverFrontend(&out, &err)
	b, err := c.newCompilation(nil, nil, sourcefs.Module{})
	if err != nil {
		return nil, err
	}
	files, err := b.lookup.readFiles(dir, names)
	if err != nil {
		return nil, err
	}
	return b.lower("", files)
}

// ReadFiles loads one package from the root of dir. It accepts .xgo, .gop,
// .gox and the class extensions from LookupClass, GoxMod or API. Hidden files,
// tests, links and subdirectories are skipped.
func (c Config) ReadFiles(dir fs.FS) (out map[string][]byte, err error) {
	defer recoverFrontend(&out, &err)
	_, lookup, err := c.loadProjects(nil)
	if err != nil {
		return nil, err
	}
	return lookup.readFiles(dir, nil)
}

func (lookup classLookup) readFiles(dir fs.FS, names []string) (map[string][]byte, error) {
	if dir == nil {
		return nil, fs.ErrInvalid
	}
	selected := len(names) > 0
	if !selected {
		entries, err := fs.ReadDir(dir, ".")
		if err != nil {
			return nil, err
		}
		names = make([]string, 0, len(entries))
		for _, e := range entries {
			if e.Type().IsRegular() && lookup.accepts(e.Name()) {
				names = append(names, e.Name())
			}
		}
	}
	files := make(map[string][]byte, len(names))
	for _, name := range names {
		if _, ok := files[name]; ok {
			continue
		}
		if selected {
			if !fs.ValidPath(name) || !lookup.accepts(name) {
				return nil, fmt.Errorf("%s: %w", name, parser.ErrUnknownFileKind)
			}
			info, err := fs.Lstat(dir, name)
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() {
				return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrInvalid}
			}
		}
		data, err := fs.ReadFile(dir, name)
		if err != nil {
			return nil, err
		}
		files[name] = data
	}
	return files, nil
}

// SourceMatcher snapshots the files selected by Parse and returns a predicate
// for later edits to the same in-memory package. It ignores assets, tests and
// subdirectories. Changes to dependencies or the host configuration require
// a fresh compilation. Serialize calls if LookupClass is set.
func (c Config) SourceMatcher(files map[string][]byte) (match func(map[string][]byte) bool, err error) {
	defer recoverFrontend(&match, &err)
	_, lookup, err := c.loadProjects(nil)
	if err != nil {
		return nil, err
	}
	snapshot := make(map[string]string)
	for name, src := range files {
		if lookup.accepts(name) {
			snapshot[name] = string(src)
		}
	}
	return func(next map[string][]byte) bool {
		count := 0
		for name, src := range next {
			if !lookup.accepts(name) {
				continue
			}
			if old, ok := snapshot[name]; !ok || old != string(src) {
				return false
			}
			count++
		}
		return count == len(snapshot)
	}, nil
}
