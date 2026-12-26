package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/goplus/mod/modfile"
)

const hintPrefix = "//ixgo:"

// Packages participate in go list. Resolve declaration targets later, once
// the target build has selected the framework's source files.
type hostHints struct {
	goFile     string // implicit GOFILE, empty for an explicit -hints path
	packages   []string
	instances  []instanceRule
	directives []hostDirective
}

type hostDirective struct {
	pos     token.Position
	name    string
	targets []string
}

func hintComments(file *ast.File) iter.Seq2[*ast.CommentGroup, *ast.Comment] {
	return func(yield func(*ast.CommentGroup, *ast.Comment) bool) {
		for _, group := range file.Comments {
			for _, c := range group.List {
				if strings.HasPrefix(c.Text, hintPrefix) && !yield(group, c) {
					return
				}
			}
		}
	}
}

func parseHint(fset *token.FileSet, c *ast.Comment) hostDirective {
	words := strings.Fields(c.Text)
	return hostDirective{fset.PositionFor(c.Pos(), false), words[0], words[1:]}
}

func readHostHints(name string) (hostHints, error) {
	var h hostHints
	if name == "" {
		name = os.Getenv("GOFILE")
		if name == "" {
			return h, nil
		}
		h.goFile = name
	}
	if filepath.Ext(name) != ".go" {
		return h, fmt.Errorf("-hints requires a Go file, got %q", name)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, nil, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return h, err
	}
	for _, c := range hintComments(file) {
		if err := h.add(parseHint(fset, c)); err != nil {
			return h, err
		}
	}
	if h.goFile == "" && len(h.directives) == 0 && len(h.packages) == 0 && len(h.instances) == 0 {
		return h, fmt.Errorf("%s: no %s directives", name, hintPrefix)
	}
	return h, nil
}

func (h *hostHints) add(d hostDirective) error {
	pos, name, targets := d.pos, d.name, d.targets
	if name == "//ixgo:instance" {
		if len(targets) == 0 {
			return fmt.Errorf("%s: %s: expected package.Function", pos, name)
		}
		for _, key := range targets {
			n := strings.LastIndexByte(key, '.')
			if n <= 0 || !validHostPath(key[:n]) || !token.IsIdentifier(key[n+1:]) || !token.IsExported(key[n+1:]) {
				return fmt.Errorf("%s: %s: expected package.Function, got %q", pos, name, key)
			}
			h.instances = append(h.instances, instanceRule{key[:n], key[n+1:]})
		}
		return nil
	}
	if name != "//ixgo:package" {
		h.directives = append(h.directives, d)
		return nil
	}
	if len(targets) == 0 {
		return fmt.Errorf("%s: %s: missing import path", pos, name)
	}
	for _, path := range targets {
		if !validHostPath(path) || strings.HasSuffix(path, ".go") {
			return fmt.Errorf("%s: %s: expected a Go import path, got %q", pos, name, path)
		}
	}
	h.packages = append(h.packages, targets...)
	return nil
}

type hostSelection struct {
	packageBindings
	functions map[string][]*ast.FuncDecl // grouped by target filename
	exits     []classExit
}

func (h hostHints) resolve(mod *modfile.File, exports exportFiles) (hostSelection, error) {
	var g hostSelection
	// In framework sources readHints handles declaration-level directives.
	if len(h.directives) == 0 || h.goFile != "" && exports.isPackageFile(h.goFile) {
		return g, nil
	}
	for _, project := range mod.Projects {
		path := project.PkgPaths[0] // validated by frameworkClasses
		if g.Path != "" && g.Path != path {
			return g, fmt.Errorf("-hints requires a single framework package")
		}
		g.Path = path
	}
	g.functions = make(map[string][]*ast.FuncDecl)
	decls := exports.valueDecls(g.Path)
	for _, d := range h.directives {
		if len(d.targets) == 0 {
			return g, fmt.Errorf("%s: %s: missing target", d.pos, d.name)
		}
		if d.name == "//ixgo:scoped-exit" {
			if len(d.targets) != 3 || slices.ContainsFunc(d.targets, func(s string) bool {
				return !token.IsIdentifier(s) || !token.IsExported(s)
			}) {
				return g, fmt.Errorf("%s: %s: expected Scope Method Code", d.pos, d.name)
			}
			for _, v := range g.exits {
				if v.method == d.targets[1] {
					return g, fmt.Errorf("%s: %s: duplicate method %s", d.pos, d.name, v.method)
				}
			}
			g.exits = append(g.exits, classExit{scope: d.targets[0], method: d.targets[1], code: d.targets[2]})
			continue
		}
		for _, target := range d.targets {
			if err := g.apply(d.name, target, decls, exports); err != nil {
				return g, fmt.Errorf("%s: %s %s: %w", d.pos, d.name, target, err)
			}
		}
	}
	return g, nil
}

func (exports exportFiles) isPackageFile(name string) bool {
	info, err := os.Stat(name)
	if err != nil {
		return false
	}
	base := filepath.Base(name)
	for path := range exports.archives {
		if slices.Contains(exports.GoFiles[path], base) {
			if src, err := fs.Stat(exports.Dirs[path], base); err == nil && os.SameFile(info, src) {
				return true
			}
		}
	}
	return false
}

func appendHint[T comparable](items []T, item T, label string) ([]T, error) {
	if slices.Contains(items, item) {
		return items, fmt.Errorf("duplicate %s", label)
	}
	return append(items, item), nil
}

func (g *hostSelection) apply(directive, target string, decls valueDecls, exports exportFiles) error {
	if directive == "//ixgo:source" {
		var err error
		if !strings.HasSuffix(target, ".go") {
			fn := decls[target].FuncDecl
			if fn == nil || fn.Recv != nil || !fn.Name.IsExported() {
				return fmt.Errorf("expected an exported package function for this target")
			}
			name := exports.Positions.PositionFor(fn.Pos(), false).Filename
			g.functions[name], err = appendHint(g.functions[name], fn, "source")
			return err
		}
		if !slices.Contains(exports.GoFiles[g.Path], target) {
			return fmt.Errorf("not a Go file for this target")
		}
		g.SourceFiles, err = appendHint(g.SourceFiles, target, "source")
		return err
	}
	if directive == "//ixgo:forward" {
		i := strings.LastIndexByte(target, '.')
		if i < 0 {
			return fmt.Errorf("expected Type.Method.parameter")
		}
		return applyHint(&g.packageBindings, decls[target[:i]].FuncDecl, directive, target[i+1:])
	}
	return applyHint(&g.packageBindings, decls[target].FuncDecl, directive)
}

func nativeHint(g *packageBindings, fn *ast.FuncDecl) bool {
	if fn.Recv == nil {
		return slices.Contains(g.Exclude, fn.Name.Name)
	}
	return slices.ContainsFunc(g.Objects[receiverName(fn.Recv)].Forward, func(arg string) bool {
		return strings.HasPrefix(arg, fn.Name.Name+".")
	})
}

// Only inspect files selected by go list for this target. Unattached
// directives are errors so a misplaced exclusion cannot grant an API.
func readHints(g *packageBindings, exports exportFiles, files []string) error {
	for _, name := range files {
		shared := slices.Contains(g.SourceFiles, name)
		marker := hintPrefix
		if shared {
			marker = ""
		}
		src, err := exports.Source(g.Path, name, marker)
		if err != nil {
			return err
		}
		file := src.Tree
		if file == nil {
			continue
		}
		decls := file.Decls
		for group, c := range hintComments(file) {
			d := parseHint(exports.Positions, c)
			pos := d.pos
			if d.name == "//ixgo:source" && len(d.targets) == 0 && c.Pos() < file.Package &&
				len(bytes.TrimSpace(src.Data[pos.Offset-pos.Column+1:pos.Offset])) == 0 {
				if !shared {
					g.SourceFiles = append(g.SourceFiles, name)
					shared = true
				}
				continue
			}
			if shared {
				return fmt.Errorf("%s: %s: move native declarations out of shared source", pos, c.Text)
			}
			// Both lists are in source order. Only the next declaration
			// can own this group, including multiple hints on one method.
			for len(decls) > 0 && decls[0].Pos() < c.Pos() {
				decls = decls[1:]
			}
			var fn *ast.FuncDecl
			if len(decls) > 0 {
				fn, _ = decls[0].(*ast.FuncDecl)
				if fn != nil && fn.Doc != group {
					fn = nil
				}
			}
			if err := applyHint(g, fn, d.name, d.targets...); err != nil {
				return fmt.Errorf("%s: %s: %w", pos, c.Text, err)
			}
		}
		if shared {
			for _, decl := range file.Decls {
				if fn, ok := decl.(*ast.FuncDecl); ok && nativeHint(g, fn) {
					return fmt.Errorf("%s: move native declaration %s out of shared source", name, fn.Name)
				}
			}
		}
	}
	return nil
}

func applyHint(g *packageBindings, fn *ast.FuncDecl, directive string, args ...string) error {
	var err error
	switch directive {
	case "//ixgo:source":
		return fmt.Errorf("expected a separate line before package")
	case "//ixgo:exclude":
		if len(args) != 0 || fn == nil || fn.Recv != nil || !fn.Name.IsExported() {
			return fmt.Errorf("expected an exported package function")
		}
		g.Exclude, err = appendHint(g.Exclude, fn.Name.Name, "exclusion")
	case "//ixgo:forward":
		if fn == nil || fn.Recv == nil || !fn.Name.IsExported() {
			return fmt.Errorf("expected an exported method")
		}
		name := receiverName(fn.Recv)
		if !token.IsExported(name) || len(args) != 1 || !hasParameter(fn, args[0]) {
			return fmt.Errorf("expected one parameter of an exported method on an exported type")
		}
		if g.Objects == nil {
			g.Objects = make(map[string]objectBinding)
		}
		obj := g.Objects[name]
		obj.Forward, err = appendHint(obj.Forward, fn.Name.Name+"."+args[0], "forward")
		g.Objects[name] = obj
	default:
		return fmt.Errorf("unknown directive")
	}
	return err
}

func hasParameter(fn *ast.FuncDecl, name string) bool {
	for _, field := range fn.Type.Params.List {
		for _, param := range field.Names {
			if param.Name != "_" && param.Name == name {
				return true
			}
		}
	}
	return false
}
