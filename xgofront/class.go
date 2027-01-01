package xgofront

import (
	"archive/zip"
	"errors"
	"fmt"
	"go/token"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/goplus/mod/modfile"
	"github.com/joeykchen/ixgo2/internal/sourcefs"
	"github.com/joeykchen/ixgo2/internal/typecheck"
)

// CheckEntry checks a gox.mod project pattern or a plain XGo main.
// A generated host can opt into this check before compiling a file set.
func CheckEntry(files map[string][]byte, pattern string) error {
	for _, name := range [...]string{"main.xgo", "main.gop"} {
		if _, ok := files[name]; ok {
			return nil
		}
	}
	if strings.HasPrefix(pattern, "main.") || strings.HasPrefix(pattern, "main_") {
		if _, ok := files[pattern]; ok && validEntryName(pattern) {
			return nil
		}
	} else if ext := strings.TrimPrefix(pattern, "*"); ext != "" {
		for name := range files {
			base, suffix := modfile.SplitFname(name)
			if suffix == ext && base != "" && validEntryName(name) && classFilename(name, base, suffix) {
				return nil
			}
		}
	}
	return fmt.Errorf("project requires %s, main.xgo or main.gop", pattern)
}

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

// AddClassImports installs implicit imports in the project owning filename
// and its work classes. A batch shares a single project lookup and is applied
// atomically. Empty names use the declared package names.
func (c *Config) AddClassImports(filename string, imports ...modfile.Import) error {
	if len(imports) == 0 {
		return nil
	}
	for _, imp := range imports {
		if imp.Path == "" || imp.Name != "" && (imp.Name == "_" || !token.IsIdentifier(imp.Name)) {
			return fmt.Errorf("XGo: expected a package path and an optional import name")
		}
	}
	p, _, err := c.ClassInfo(filename)
	if err != nil {
		return err
	}
	if p == nil {
		for _, imp := range imports {
			if imp.Name != "" {
				return fmt.Errorf("XGo: import %q requires a class project for %q", imp.Name, filename)
			}
		}
		return nil
	}

	add, err := checkClassImports(p, imports, c.declaredName)
	if err != nil || len(add) == 0 {
		return err
	}
	// A Config copied from a host must keep its own imports.
	extra := make(map[string][]*modfile.Import, len(c.classImports)+1)
	maps.Copy(extra, c.classImports)
	if prev := extra[p.Ext]; len(prev) != 0 {
		add = slices.Concat(prev, add)
	}
	extra[p.Ext] = add
	c.classImports = extra
	return nil
}

// Registration can inspect declarations without calling an importer. The
// compiler checks names from archives and source packages when it loads them.
func (c Config) declaredName(path string) (string, error) {
	return typecheck.DeclarationName(c.Declarations[path]), nil
}

func (s *Source) importedName(path string) (string, error) {
	pkg, err := s.Imports.Import(path)
	if err != nil {
		return "", err
	}
	return pkg.Name(), nil
}

// XGo stores implicit imports by their visible name. Check existing
// and requested imports together, returning only the new ones in input order.
func checkClassImports(p *modfile.Project, imports []modfile.Import, resolve func(string) (string, error)) ([]*modfile.Import, error) {
	names := make(map[string]string, len(p.Import)+len(imports))
	unknown := make(map[string]bool)
	accept := func(name, path string) (bool, error) {
		if name == "" {
			var err error
			name, err = resolve(path)
			if err != nil {
				return false, err
			}
			if name == "" {
				// Archive and source packages may only be known at compile time.
				seen := unknown[path]
				unknown[path] = true
				return !seen, nil
			}
		}
		prev, seen := names[name]
		if seen && prev != path {
			return false, fmt.Errorf("XGo project %s already imports %q as %s, cannot add %q", p.Class, prev, name, path)
		}
		names[name] = path
		return !seen, nil
	}
	for _, imp := range p.Import {
		if _, err := accept(imp.Name, imp.Path); err != nil {
			return nil, err
		}
	}
	add := make([]*modfile.Import, 0, len(imports))
	for _, imp := range imports {
		ok, err := accept(imp.Name, imp.Path)
		if err != nil {
			return nil, err
		}
		if ok {
			add = append(add, &modfile.Import{Name: imp.Name, Path: imp.Path})
		}
	}
	return add, nil
}

type classLookup func(string) (*modfile.Project, bool)

func validEntryName(name string) bool { return !strings.ContainsAny(name, "/\\\r\n\x00") }

func classFilename(name, base, ext string) bool {
	if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
		return false
	}
	// In App_test_flow.gox the class suffix is _flow.gox, so this is not a test.
	if strings.HasSuffix(ext, ".gox") {
		return !strings.HasSuffix(ext, "test.gox")
	}
	return !strings.HasSuffix(base, "_test")
}

func (lookup classLookup) accepts(name string) bool {
	if !validEntryName(name) {
		return false
	}
	base, ext := modfile.SplitFname(name)
	if ext == ".go" {
		// The entry is regenerated from scripts on each build.
		return name != "xgo_autogen.go" && !sourcefs.IgnoreGo(name, false)
	}
	if !classFilename(name, base, ext) {
		return false
	}
	if ext == ".xgo" || ext == ".gop" || strings.HasSuffix(ext, ".gox") {
		return true
	}
	p, ok := lookup(ext)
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
