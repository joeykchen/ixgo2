package xgofront

import (
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	xast "github.com/goplus/xgo/ast"
	xtoken "github.com/goplus/xgo/token"
)

// A class var is an instance field. Give each embedded field a package
// variable and initialize the field through XGo's usual class initializer.
func classEmbeds(name string, file *xast.File) (*xast.File, error) {
	fields := file.ClassFields
	if fields == nil {
		return nil, nil
	}
	if fields.Lparen.IsValid() && hasDirective(fields.Doc, "//go:embed") {
		return nil, fmt.Errorf("%s: go:embed must precede an individual field", path.Base(name))
	}
	var extra *xast.File
	for i, s := range fields.Specs {
		v := s.(*xast.ValueSpec)
		doc := v.Doc
		if !fields.Lparen.IsValid() {
			doc = fields.Doc
		}
		if !hasDirective(doc, "//go:embed") {
			continue
		}
		if len(v.Names) != 1 || v.Type == nil || len(v.Values) != 0 {
			return nil, fmt.Errorf("%s: go:embed requires a single typed field without an initializer", path.Base(name))
		}
		if extra == nil {
			if !slices.ContainsFunc(file.Imports, func(imp *xast.ImportSpec) bool {
				p, _ := strconv.Unquote(imp.Path.Value)
				return p == "embed"
			}) {
				return nil, fmt.Errorf("%s: go:embed requires importing embed", path.Base(name))
			}
			extra = &xast.File{Package: file.Package, Name: file.Name, Code: file.Code, NoPkgDecl: file.NoPkgDecl, Imports: file.Imports}
			for _, d := range file.Decls {
				if imp, ok := d.(*xast.GenDecl); ok && imp.Tok == xtoken.IMPORT {
					extra.Decls = append(extra.Decls, imp)
				}
			}
		}
		id := &xast.Ident{Name: fmt.Sprintf("__ixgo_embed_%x_%d", path.Base(name), i), NamePos: v.Pos()}
		use := *id
		v.Values = []xast.Expr{&use}
		backing := &xast.ValueSpec{Names: []*xast.Ident{id}, Type: v.Type}
		extra.Decls = append(extra.Decls, &xast.GenDecl{Doc: doc, TokPos: v.Pos(), Tok: xtoken.VAR, Specs: []xast.Spec{backing}})
	}
	return extra, nil
}

func hasDirective(group *xast.CommentGroup, directive string) bool {
	if group != nil {
		for _, c := range group.List {
			if rest, ok := strings.CutPrefix(c.Text, directive); ok && (rest == "" || rest[0] == ' ' || rest[0] == '\t') {
				return true
			}
		}
	}
	return false
}
