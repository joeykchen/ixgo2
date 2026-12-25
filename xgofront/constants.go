package xgofront

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strconv"

	xast "github.com/goplus/xgo/ast"
)

// Each build selects its own imports. Only immutable constant values can
// outlive access to the cached type graph.
type importLinks struct {
	constants map[string][]importConstant
	explicit  map[string]bool
}

type importConstant struct {
	name, typ string
	value     constant.Value
}

func (g *exportGraph) snapshotConstants(path string, pkg *types.Package) []importConstant {
	if g != nil {
		if saved, ok := g.constants[path]; ok {
			return saved
		}
	}
	var out []importConstant
	for _, name := range pkg.Scope().Names() {
		c, ok := pkg.Scope().Lookup(name).(*types.Const)
		if ok && c.Exported() {
			out = append(out, importConstant{name, types.TypeString(types.Unalias(c.Type()), nil), c.Val()})
		}
	}
	if g != nil {
		if g.constants == nil {
			g.constants = make(map[string][]importConstant)
		}
		g.constants[path] = out
	}
	return out
}

// CheckImportConstants checks the parts of an archive or custom import also
// supplied by impl. A native package can bind a subset of the API. Constants
// can be folded before that selection, so shared names must still agree.
func (src *Source) CheckImportConstants(impl *types.Package) error {
	if src.links == nil {
		return nil
	}
	for _, want := range src.links.constants[impl.Path()] {
		if err := want.check(impl); err != nil {
			return err
		}
	}
	return nil
}

func (want importConstant) check(pkg *types.Package) error {
	got := pkg.Scope().Lookup(want.name)
	if got == nil {
		return nil
	}
	c, ok := got.(*types.Const)
	if !ok {
		return fmt.Errorf("import %q: XGo constant %s conflicts with SourcePackage %v", pkg.Path(), want.name, got)
	}
	// ixgo2gen's literals option intentionally strips the native type.
	t := types.Unalias(c.Type())
	basic, _ := t.(*types.Basic)
	untyped := basic != nil && basic.Info()&types.IsUntyped != 0
	sameType := untyped || types.TypeString(t, nil) == want.typ
	if sameType && c.Val().Kind() == want.value.Kind() && constant.Compare(c.Val(), token.EQL, want.value) {
		return nil
	}
	return fmt.Errorf("import %q: XGo constant %s %s=%s conflicts with SourcePackage %s %v=%s", pkg.Path(), want.name, want.typ, want.value, want.name, t, c.Val())
}

func (s *Source) trackImports(pkg *xast.Package) {
	if s.links == nil {
		return
	}
	for _, f := range pkg.Files {
		for _, imp := range f.Imports {
			name, _ := strconv.Unquote(imp.Path.Value)
			if len(s.links.constants[name]) == 0 && s.Declarations[name] == nil {
				continue
			}
			if s.links.explicit == nil {
				s.links.explicit = make(map[string]bool)
			}
			s.links.explicit[name] = true
		}
	}
}

// LinkFiles includes explicit imports with bound source even if folding a
// constant removed the last selector. The original AST remains reusable.
func (s *Source) LinkFiles(bound func(string) bool) []*ast.File {
	files := s.Files()
	if bound == nil || s.links == nil || len(s.links.explicit) == 0 {
		return files
	}
	missing := maps.Clone(s.links.explicit)
	for _, imp := range s.File.Imports {
		name, _ := strconv.Unquote(imp.Path.Value)
		delete(missing, name)
	}
	var extra []*ast.ImportSpec
	decl := &ast.GenDecl{Tok: token.IMPORT}
	for _, name := range slices.Sorted(maps.Keys(missing)) {
		if bound(name) {
			imp := &ast.ImportSpec{Name: ast.NewIdent("_"), Path: &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(name)}}
			extra = append(extra, imp)
			decl.Specs = append(decl.Specs, imp)
		}
	}
	if len(extra) != 0 {
		file := *s.File
		file.Imports = slices.Concat(extra, file.Imports)
		file.Decls = append([]ast.Decl{decl}, file.Decls...)
		files[len(files)-1] = &file
	}
	return files
}
