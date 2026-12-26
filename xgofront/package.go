package xgofront

import (
	"bytes"
	"errors"
	"go/ast"
	"go/types"
	"slices"

	"github.com/goplus/gogen"
	"github.com/joeykchen/ixgo2/internal/typecheck"
)

// Package holds a single XGo compilation. Access its views serially.
type Package struct {
	generated *gogen.Package
	src       Source
}

var errEmptyPackage = errors.New("XGo compile: empty package")

// MainPkg returns the generated main package, or nil for an empty package.
func (p *Package) MainPkg() *gogen.Package {
	if p == nil {
		return nil
	}
	return p.generated
}

// ForEachFile visits each generated Go file.
func (p *Package) ForEachFile(visit func(*gogen.Package, string)) {
	if p.MainPkg() != nil {
		p.generated.ForEachFile(func(name string, _ *gogen.File) { visit(p.generated, name) })
	}
}

func sourceAST(pkg *Package, err error) (*Source, error) {
	if err != nil {
		return nil, err
	}
	return pkg.AST()
}

// AST returns the same syntax tree for this package on each call.
func (p *Package) AST() (*Source, error) {
	if p.MainPkg() == nil {
		return nil, errEmptyPackage
	}
	if p.src.File == nil {
		tree := p.generated.CommentedASTFile()
		if tree == nil {
			return nil, errors.New("XGo compile: missing generated file")
		}
		p.src.Fset, p.src.File, p.src.comments = p.generated.Fset, tree.Node.(*ast.File), tree.CommentedStmts
		p.src.prepareGoFile()
	}
	return &p.src, nil
}

// Files returns the Go package in initialization order. Companion Go files
// precede the lowered XGo tree. Each call returns a fresh slice of the same ASTs.
func (s *Source) Files() []*ast.File {
	return append(slices.Clip(s.goFiles), s.File)
}

// Check returns the package and type facts for the current tree, including
// builtins and imports from this compilation. The result is invalid after
// editing the tree. Inside WithAST it is valid only during the callback.
func (s *Source) Check() (*types.Package, *types.Info, error) {
	info := typecheck.NewInfo()
	info.FileVersions = make(map[*ast.File]string)
	pkg, err := s.CheckInfo(info)
	if err != nil {
		return nil, nil, err
	}
	return pkg, info, nil
}

// CheckInfo checks the current tree like Check, recording only the non-nil
// maps in info. Pass nil to check the package without recording type facts.
func (s *Source) CheckInfo(info *types.Info) (*types.Package, error) {
	if s == nil || s.File == nil || s.File.Name == nil || s.Fset == nil {
		return nil, errEmptyPackage
	}
	name := s.File.Name.Name
	pkg, err := builtinScope(name, name, s.builtins)
	if err != nil {
		return nil, err
	}
	if pkg == nil {
		pkg = types.NewPackage(name, name)
	}
	if err := typecheck.CheckInto(s.Fset, s.Files(), pkg, s.Imports, false, s.module.GoVersion, info); err != nil {
		return nil, err
	}
	return pkg, nil
}

// ToSource renders the generated Go file with its original line directives.
// Companion Go files remain separate and are available through Source.Files.
func (p *Package) ToSource() ([]byte, error) { return p.render("") }

func (p *Package) render(header string) ([]byte, error) {
	if p.MainPkg() == nil {
		return nil, errEmptyPackage
	}
	if p.src.File != nil {
		defer p.src.hideAnchors()()
	}
	var buf bytes.Buffer
	buf.WriteString(header)
	if err := p.generated.WriteTo(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
