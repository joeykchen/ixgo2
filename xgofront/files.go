package xgofront

import (
	"fmt"
	"io/fs"

	"github.com/goplus/xgo/parser"
	"github.com/joeykchen/ixgo2/internal/buildcfg"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
)

// ParseFS lowers a package from the root of dir. With no names it reads
// all eligible files. Explicit names must refer to regular source files.
func (c Config) ParseFS(dir fs.FS, names ...string) (out *Package, err error) {
	defer recoverFrontend(&out, &err)
	return c.parseFS(dir, buildcfg.Module{}, names)
}

func (c Config) parseFS(dir fs.FS, mod buildcfg.Module, names []string) (*Package, error) {
	var root fs.FS
	if mod.Path != "" {
		root = dir
	}
	b, err := c.newCompilation(nil, root, mod)
	if err != nil {
		return nil, err
	}
	files, err := b.lookup.readFiles(dir, names)
	if err != nil {
		return nil, err
	}
	return b.lowerEntry(files)
}

// ReadFiles loads one package from the root of dir. It accepts .go, .xgo, .gop,
// .gox and the class extensions from LookupClass, GoxMod or API. It skips
// tests, links, subdirectories and names beginning with "." or "_".
func (c Config) ReadFiles(dir fs.FS) (out map[string][]byte, err error) {
	defer recoverFrontend(&out, &err)
	lookup, ctx, err := c.selection()
	if err != nil {
		return nil, err
	}
	return sourcefs.ReadDir[[]byte](dir, lookup.accepts, &ctx)
}

func (c Config) selection() (classLookup, sourcefs.Context, error) {
	_, lookup, err := c.loadProjects(nil)
	if err != nil {
		return nil, sourcefs.Context{}, err
	}
	ctx, err := sourcefs.NewContext(c.Target, c.BuildTags)
	if c.LookupClass != nil {
		lookup = lookup.forBuild(nil)
	}
	return lookup, ctx, err
}

func (lookup classLookup) readFiles(dir fs.FS, names []string) (map[string][]byte, error) {
	if len(names) == 0 {
		return sourcefs.ReadDir[[]byte](dir, lookup.accepts, nil)
	}
	if dir == nil {
		return nil, fs.ErrInvalid
	}
	files := make(map[string][]byte, len(names))
	for _, name := range names {
		if _, ok := files[name]; ok {
			continue
		}
		data, err := lookup.readFile(dir, name)
		if err != nil {
			return nil, err
		}
		files[name] = data
	}
	return files, nil
}

func (lookup classLookup) readFile(dir fs.FS, name string) ([]byte, error) {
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
	return fs.ReadFile(dir, name)
}

func (lookup classLookup) matches(ctx *sourcefs.Context, name string, data []byte) (ok bool, err error) {
	defer recoverFrontend(&ok, &err)
	if !lookup.accepts(name) {
		return false, nil
	}
	return ctx.MatchSource(name, data)
}

// SourceMatcher snapshots the files selected by Parse and returns a predicate
// for later edits to the same in-memory package. It ignores assets, tests and
// subdirectories. Changes to dependencies or the host configuration require
// a fresh compilation. Serialize calls if LookupClass is set. The predicate
// may query the same extension on each edit. A LookupClass panic returns
// an error during snapshot creation and false when matching an edit.
func (c Config) SourceMatcher(files map[string][]byte) (match func(map[string][]byte) bool, err error) {
	defer recoverFrontend(&match, &err)
	lookup, ctx, err := c.selection()
	if err != nil {
		return nil, err
	}
	snapshot := make(map[string]string)
	for name, src := range files {
		ok, err := lookup.matches(&ctx, name, src)
		if err != nil {
			return nil, err
		}
		if ok {
			snapshot[name] = string(src)
		}
	}
	if c.LookupClass != nil {
		lookup = c.LookupClass
	}
	return lookup.sourceMatcher(ctx, snapshot), nil
}

func (lookup classLookup) sourceMatcher(ctx sourcefs.Context, snapshot map[string]string) func(map[string][]byte) bool {
	return func(next map[string][]byte) bool {
		seen := 0
		for name, data := range next {
			// Known sources must keep their contents. Only other names
			// need another build constraint or class lookup.
			if old, ok := snapshot[name]; ok {
				if old != string(data) {
					return false
				}
				seen++
			} else if selected, err := lookup.matches(&ctx, name, data); err != nil || selected {
				return false
			}
		}
		return seen == len(snapshot)
	}
}
