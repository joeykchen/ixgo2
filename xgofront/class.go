package xgofront

import (
	"archive/zip"
	"errors"
	"fmt"
	"go/token"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/goplus/mod/modfile"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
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
	project, isProject = c.buildLookup(lookup).project(filename)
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
	if path == "" || name != "" && !token.IsIdentifier(name) {
		return fmt.Errorf("XGo: expected a package path and an optional import name")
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
	if strings.ContainsAny(name, "/\\\r\n\x00") {
		return false
	}
	ext := path.Ext(name)
	if ext == ".go" {
		// The entry is regenerated from scripts on each build.
		return name != "xgo_autogen.go" && !sourcefs.IgnoreGo(name, false)
	}
	classExt := modfile.ClassExt(name)
	if strings.HasPrefix(name, ".") || strings.HasSuffix(strings.TrimSuffix(name, ext), "_test") ||
		strings.HasSuffix(classExt, "test.gox") {
		return false
	}
	if ext == ".xgo" || ext == ".gop" || ext == ".gox" {
		return true
	}
	p, ok := lookup(classExt)
	return ok && p != nil
}

func (c Config) loadProjects(graph *exportGraph) (*zip.Reader, classLookup, error) {
	api, err := graph.open(c.API)
	if err != nil {
		return nil, nil, err
	}
	lookup := classLookup(c.LookupClass)
	if lookup == nil {
		projects, err := graph.projectIndex(api, c.GoxMod)
		if err != nil {
			return nil, nil, err
		}
		lookup = projects.lookup
	}
	return api, lookup, nil
}

// Cache custom lookups and import views only for the duration of one build.
// Editor matchers must not retain an entry for every observed file extension.
func (c Config) buildLookup(lookup classLookup) classLookup {
	if c.LookupClass == nil && len(c.classImports) == 0 {
		return lookup
	}
	return lookup.forBuild(c.classImports)
}

type projectIndex map[string]*modfile.Project

func (index projectIndex) lookup(ext string) (*modfile.Project, bool) {
	p := index[ext]
	return p, p != nil
}

// Only the archive's own gox.mod belongs to the graph. Explicit overrides,
// callback results and additional imports are local to one build.
func (g *exportGraph) projectIndex(api *zip.Reader, data []byte) (projectIndex, error) {
	archived := data == nil && api != nil
	if archived {
		if g != nil && g.projects != nil {
			return g.projects, nil
		}
		var err error
		data, err = fs.ReadFile(api, "gox.mod")
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	index := make(projectIndex)
	if data != nil {
		m, err := modfile.Parse("gox.mod", data, nil)
		if err != nil {
			return nil, err
		}
		for _, p := range m.Projects {
			index[p.Ext] = p
			for _, w := range p.Works {
				index[w.Ext] = p
			}
		}
	}
	if archived && g != nil {
		g.projects = index
	}
	return index, nil
}

// Preserve project identity across extensions, parsing and lowering.
func (lookup classLookup) forBuild(imports map[string][]*modfile.Import) classLookup {
	projects := make(projectIndex)
	views := make(map[*modfile.Project]*modfile.Project)
	return func(ext string) (*modfile.Project, bool) {
		if p, ok := projects[ext]; ok {
			return p, p != nil
		}
		p, ok := lookup(ext)
		if !ok || p == nil {
			projects[ext] = nil
			return nil, false
		}
		if extra := imports[p.Ext]; len(extra) > 0 {
			if views[p] == nil {
				q := *p
				q.Import = slices.Concat(p.Import, extra)
				views[p] = &q
			}
			p = views[p]
		}
		projects[ext] = p
		return p, true
	}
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
