// Package corpus inventories test inputs without loading or executing the tested
// package. Discovery is independent of the host's build tags and import paths.
package corpus

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"go/version"
	"io/fs"
	"path"
	"runtime"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Location identifies a source expression by physical file and line. Test is
// the enclosing function or package-level declaration, including helpers.
type Location struct {
	Path, Test string
	Line       int
}

// Script is a Go file with at least one declaration. It must parse but need
// not type check. Fragments and dynamically constructed sources are excluded.
// Location is the first occurrence. Locations includes all distinct sites.
type Script struct {
	Location
	Source, Package            string
	HasMain, NoArgs, NoResults bool
	Testdata, Template         bool
	Locations                  []Location
	// Preserve the raw template and ID even when its test instantiates
	// several receiver types using strings.ReplaceAll.
	Receivers []Instance
	// Assembly leaves the raw header available for a separate diagnostic.
	Assembly []Instance
}

type Instance struct{ Base, Source string }

type Report struct {
	Files       []string
	Tests       []Location
	Directories map[string]int // number of Test functions per directory
	Scripts     []Script
	// Keep multiline XGo inputs separate from Go replay counts.
	XGoInputs map[string][]string
}

type scanner struct {
	Report
	root  fs.FS
	fset  *token.FileSet
	index map[string]int
}

// Scan reads *_test.go files and their testdata, SCCP and patch inputs.
// Paths are relative to root, in fs.WalkDir order.
func Scan(root fs.FS) (*Report, error) {
	s := scanner{root: root, fset: token.NewFileSet(), index: make(map[string]int)}
	s.Directories = make(map[string]int)
	s.XGoInputs = make(map[string][]string)
	type group struct {
		files []*ast.File
		info  types.Info
	}
	groups := make(map[string]*group)
	var files []*ast.File
	err := fs.WalkDir(root, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || !strings.HasSuffix(name, "_test.go") {
			return err
		}
		data, err := fs.ReadFile(root, name)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(s.fset, name, data, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		key := path.Join(path.Dir(name), file.Name.Name)
		if groups[key] == nil {
			groups[key] = &group{}
		}
		groups[key].files = append(groups[key].files, file)
		s.Files = append(s.Files, name)
		files = append(files, file)
		return nil
	})
	if err != nil {
		return nil, err
	}

	// No importer: unresolved symbols are expected. Retain only the constant
	// values go/types can prove from these files, respecting lexical scope.
	for key, g := range groups {
		g.info.Types = make(map[ast.Expr]types.TypeAndValue)
		cfg := types.Config{Error: func(error) {}}
		_, _ = cfg.Check(key, s.fset, g.files, &g.info)
	}
	for i, f := range files {
		name := s.Files[i]
		g := groups[path.Join(path.Dir(name), f.Name.Name)]
		before := len(s.Tests)
		if err := s.scanFile(name, f, &g.info); err != nil {
			return nil, err
		}
		s.Directories[path.Dir(name)] += len(s.Tests) - before
	}
	return &s.Report, nil
}

func isTest(name string) bool {
	rest, ok := strings.CutPrefix(name, "Test")
	r, _ := utf8.DecodeRuneInString(rest)
	return ok && !unicode.IsLower(r)
}

func (s *scanner) scanFile(name string, f *ast.File, info *types.Info) error {
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			owner := d.Name.Name
			if d.Recv == nil && isTest(owner) {
				s.Tests = append(s.Tests, Location{name, owner, s.line(d)})
			}
			if d.Body != nil {
				s.expressions(name, owner, d.Body, info)
				switch {
				case name == "instruction_test.go" && owner == "TestDescriptionPreservesFrameLayout",
					name == "context_test.go" && owner == "BenchmarkGenericUnsafeLayoutLoad":
					s.assembly(d.Body, info)
				case name == "transform/sccp/golden_test.go" && owner == "TestSCCPGoGolden":
					if err := s.sccpInputs(owner); err != nil {
						return err
					}
				case owner == "TestPatch" && strings.HasPrefix(name, "test/patch/") && version.Compare(f.GoVersion, runtime.Version()) <= 0:
					// Each patch test runs the adjacent main.go and declares
					// the minimum Go version providing the package API.
					if err := s.input(path.Join(path.Dir(name), "main.go"), owner, false); err != nil {
						return err
					}
				}
				if hasTemplates(name, owner) {
					if err := s.templates(name, owner, d.Body, info); err != nil {
						return err
					}
				}
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				v, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, expr := range v.Values {
					owner := v.Names[min(i, len(v.Names)-1)].Name
					if name == "interp_test.go" && owner == "testdataTests" {
						if err := s.testdata(expr, info); err != nil {
							return err
						}
					} else {
						s.expressions(name, owner, expr, info)
					}
				}
			}
		}
	}
	if name == "interp_test.go" {
		s.promotedTemplates(name, f, info)
	}
	return nil
}

func (s *scanner) line(n ast.Node) int { return s.fset.PositionFor(n.Pos(), false).Line }

func literal(info *types.Info, e ast.Expr) string {
	if v := info.Types[e].Value; v != nil && v.Kind() == constant.String {
		return constant.StringVal(v)
	}
	// A raw literal can also occur in a context the checker could not resolve.
	if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
		return constant.StringVal(constant.MakeFromLiteral(lit.Value, token.STRING, 0))
	}
	return ""
}

func (s *scanner) expressions(name, owner string, node ast.Node, info *types.Info) {
	ast.Inspect(node, func(n ast.Node) bool {
		e, ok := n.(ast.Expr)
		if !ok {
			return true
		}
		src := literal(info, e)
		if strings.Contains(src, "package") {
			s.add(src, Location{name, owner, s.line(e)})
		} else if name == "xgobuild/build_test.go" && strings.Contains(src, "\n") {
			s.XGoInputs[owner] = append(s.XGoInputs[owner], src)
		}
		// Never mistake a substring of a concatenation for a whole script.
		if b, ok := e.(*ast.BinaryExpr); ok && b.Op == token.ADD {
			return false
		}
		return src == ""
	})
}

func (s *scanner) testdata(expr ast.Expr, info *types.Info) error {
	list, ok := expr.(*ast.CompositeLit)
	if !ok {
		return fmt.Errorf("interp_test.go:%d: expected testdataTests list", s.line(expr))
	}
	for _, item := range list.Elts {
		base := literal(info, item)
		if !fs.ValidPath(base) || path.Ext(base) != ".go" {
			return fmt.Errorf("interp_test.go:%d: invalid testdata input %q", s.line(item), base)
		}
		if err := s.input(path.Join("testdata", base), "testdataTests", true); err != nil {
			return err
		}
	}
	return nil
}

// The golden tests enumerate every subdirectory. Read the original Go
// inputs, never the reference compiler's serialized SSA.
func (s *scanner) sccpInputs(owner string) error {
	const root = "transform/sccp/testdata/sccp"
	entries, err := fs.ReadDir(s.root, root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			if err := s.input(path.Join(root, entry.Name(), "in.go"), owner+"/"+entry.Name(), false); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *scanner) input(name, owner string, standalone bool) error {
	src, err := fs.ReadFile(s.root, name)
	if err != nil {
		return err
	}
	script := s.add(string(src), Location{name, owner, 1})
	if script == nil {
		return fmt.Errorf("%s: invalid Go test input", name)
	}
	if standalone {
		script.Testdata = true
	}
	return nil
}

func (s *scanner) add(src string, loc Location) *Script {
	if i, ok := s.index[src]; ok {
		script := &s.Scripts[i]
		if !slices.Contains(script.Locations, loc) {
			script.Locations = append(script.Locations, loc)
		}
		return script
	}
	file, err := parser.ParseFile(token.NewFileSet(), loc.Path, src, parser.SkipObjectResolution)
	if err != nil || len(file.Decls) == 0 {
		return nil
	}
	script := Script{Location: loc, Locations: []Location{loc}, Source: src, Package: file.Name.Name}
	for _, d := range file.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "main" {
			script.HasMain = true
			script.NoArgs = fn.Type.Params.NumFields() == 0
			script.NoResults = fn.Type.Results.NumFields() == 0
			break
		}
	}
	s.index[src] = len(s.Scripts)
	s.Scripts = append(s.Scripts, script)
	return &s.Scripts[len(s.Scripts)-1]
}
