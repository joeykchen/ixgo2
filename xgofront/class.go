package xgofront

import (
	"archive/zip"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/goplus/mod/modfile"
)

// ClassInfo returns the read-only project declaring filename's class and
// whether filename is a project file. An unknown class returns nil, false, nil.
// Directory and test filters do not apply.
func (c Config) ClassInfo(filename string) (project *modfile.Project, isProject bool, err error) {
	defer recoverFrontend(&project, &err)
	_, lookup, err := c.loadProjects(nil)
	if err != nil {
		return nil, false, err
	}
	project, isProject = lookup.project(filename)
	return project, isProject, nil
}

// AddClassImport makes a package available under name in the project owning
// filename, including its work classes. An unknown filename is a no-op.
// An empty name uses the imported package's declared name.
func (c *Config) AddClassImport(filename, name, path string) error {
	p, _, err := c.ClassInfo(filename)
	if err != nil || p == nil {
		return err
	}
	for _, imp := range p.Import {
		if imp.Name != name {
			continue
		}
		if imp.Path == path {
			return nil
		}
		if name != "" {
			return fmt.Errorf("XGo project %s already imports %q as %s", p.Class, imp.Path, name)
		}
	}
	// A Config copied from a host must keep its own imports.
	extra := make(map[string][]*modfile.Import, len(c.classImports)+1)
	maps.Copy(extra, c.classImports)
	extra[p.Ext] = append(slices.Clip(extra[p.Ext]), &modfile.Import{Name: name, Path: path})
	c.classImports = extra
	return nil
}

type classLookup func(string) (*modfile.Project, bool)

func (lookup classLookup) accepts(name string) bool {
	ext := path.Ext(name)
	classExt := modfile.ClassExt(name)
	if strings.ContainsAny(name, "/\\\r\n\x00") || strings.HasPrefix(name, ".") ||
		strings.HasSuffix(strings.TrimSuffix(name, ext), "_test") || strings.HasSuffix(classExt, "test.gox") {
		return false
	}
	if ext == ".xgo" || ext == ".gop" || ext == ".gox" {
		return true
	}
	_, ok := lookup(classExt)
	return ok
}

func (c Config) loadProjects(graph *exportGraph) (*zip.Reader, classLookup, error) {
	api, err := graph.open(c.API)
	if err != nil {
		return nil, nil, err
	}
	if api != nil && c.GoxMod == nil && c.LookupClass == nil {
		c.GoxMod, err = fs.ReadFile(api, "gox.mod")
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, nil, err
		}
	}
	// Keep the project identity stable from parsing through lowering.
	lookup := c.LookupClass
	projects := make(map[string]*modfile.Project)
	imports := c.classImports
	var views map[*modfile.Project]*modfile.Project
	withImports := func(p *modfile.Project) *modfile.Project {
		if p == nil || len(imports[p.Ext]) == 0 {
			return p
		}
		if views == nil {
			views = make(map[*modfile.Project]*modfile.Project)
		}
		if views[p] == nil {
			q := *p
			q.Import = slices.Concat(p.Import, imports[p.Ext])
			views[p] = &q
		}
		return views[p]
	}
	if lookup == nil && c.GoxMod != nil {
		m, err := modfile.Parse("gox.mod", c.GoxMod, nil)
		if err != nil {
			return nil, nil, err
		}
		for _, p := range m.Projects {
			p = withImports(p)
			projects[p.Ext] = p
			for _, w := range p.Works {
				projects[w.Ext] = p
			}
		}
	}
	return api, func(ext string) (*modfile.Project, bool) {
		p, cached := projects[ext]
		if !cached && lookup != nil {
			if project, ok := lookup(ext); ok {
				p = withImports(project)
			}
			projects[ext] = p
		}
		return p, p != nil
	}, nil
}

// Compound .gox extensions can depend on the full filename.
func (lookup classLookup) project(filename string) (*modfile.Project, bool) {
	ext := modfile.ClassExt(filename)
	p, ok := lookup(ext)
	if !ok {
		return nil, false
	}
	return p, p.IsProj(ext, filename)
}

func (lookup classLookup) classInfo(filename string) (map[string]int, bool, bool) {
	p, isProject := lookup.project(filename)
	if p == nil {
		return nil, false, false
	}
	return p.AutoLambdas, isProject, true
}
