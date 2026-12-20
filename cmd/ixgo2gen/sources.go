package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"golang.org/x/mod/module"
)

type scriptPackage struct {
	strings.Builder
	pkgName         string
	imports         map[string]string
	files           map[string]embeddedFile
	inlineFiles     map[string]string
	decls           map[string]token.Token
	sourceMethods   map[string]sourceMethod
	objects, unwrap bool
	unwrapSlice     bool
	wrapped         map[string]bool
	accessors       []string
	storage         map[string]*objectStorage
	direct          map[string]map[string]bool // method grants on native receivers, across groups
	methods         map[string]string
	interfaces      map[string]scriptInterface
}

func (s *scriptPackage) hasType(name string) bool { return s.decls[name] == token.TYPE }

func (s *scriptPackage) importPkg(base, pkgPath string) string {
	if s.imports == nil {
		s.imports = make(map[string]string)
	}
	for alias, p := range s.imports {
		if p == pkgPath {
			return alias
		}
	}
	alias := base
	for i := 1; s.imports[alias] != ""; i++ {
		alias = fmt.Sprintf("%s%d", base, i)
	}
	s.imports[alias] = pkgPath
	return alias
}

func (s *scriptPackage) String() string {
	var out strings.Builder
	out.WriteString("package ")
	out.WriteString(s.pkgName)
	if len(s.imports) != 0 {
		out.WriteString("\nimport (\n")
		for _, alias := range slices.Sorted(maps.Keys(s.imports)) {
			fmt.Fprintf(&out, "\t%s %q\n", alias, s.imports[alias])
		}
		out.WriteString(")\n")
	}
	out.WriteString(s.Builder.String())
	return out.String()
}

type embeddedFile struct {
	name, content string
}

type scriptFile struct {
	tree *ast.File
	data []byte
}

func readGoFile(fset *token.FileSet, root fs.FS, file string) (scriptFile, error) {
	if root == nil || module.CheckFilePath(file) != nil || strings.ContainsAny(file, "*?[]") || path.Ext(file) != ".go" {
		return scriptFile{}, fmt.Errorf("invalid package source file %q", file)
	}
	data, err := fs.ReadFile(root, file)
	if err != nil {
		return scriptFile{}, err
	}
	tree, err := parser.ParseFile(fset, file, data, parser.SkipObjectResolution)
	return scriptFile{tree, data}, err
}

// Sources relative to the host use go:embed. Sources from the native package
// are included as Go literals and can already have been read during discovery.
func (g *generator) addSources(pkg *types.Package, group packageBindings, root, native fs.FS, parsed map[string]scriptFile) error {
	if len(group.Sources)+len(group.SourceFiles) == 0 {
		return nil
	}
	stub, err := g.sourcePackage(pkg)
	if err != nil {
		return err
	}
	if stub.files == nil {
		stub.files = make(map[string]embeddedFile)
		stub.inlineFiles = make(map[string]string)
	}
	add := func(file string, dir fs.FS, inline bool) error {
		name := path.Base(file)
		if name == "package.go" || stub.files[name].name != "" || stub.inlineFiles[name] != "" {
			return fmt.Errorf("duplicate source filename %q", name)
		}
		src := parsed[file]
		if src.tree == nil {
			var err error
			src, err = readGoFile(token.NewFileSet(), dir, file)
			if err != nil {
				return err
			}
		}
		if src.tree.Name.Name != pkg.Name() {
			return fmt.Errorf("%s: expected script package %s, found %s", file, pkg.Name(), src.tree.Name.Name)
		}
		if err := g.indexSource(stub, pkg, src); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if inline {
			stub.inlineFiles[name] = string(src.data)
		} else {
			if err := g.claim("source:" + file); err != nil {
				return err
			}
			g.frontend.imports["_"] = types.NewPackage("embed", "embed")
			stub.files[name] = embeddedFile{file, string(src.data)}
		}
		return nil
	}
	for _, file := range group.Sources {
		if err := add(file, root, false); err != nil {
			return fmt.Errorf("%s: %w", pkg.Path(), err)
		}
	}
	for _, file := range group.SourceFiles {
		if err := add(file, native, true); err != nil {
			return fmt.Errorf("%s: %w", pkg.Path(), err)
		}
	}
	return nil
}

// Methods share generated keys. Package functions may wrap native calls.
func (g *generator) indexSource(stub *scriptPackage, pkg *types.Package, src scriptFile) error {
	path := pkg.Path()
	declare := func(name string, kind token.Token) error {
		if name == "_" {
			return nil
		}
		if stub.decls[name] != token.ILLEGAL {
			return fmt.Errorf("duplicate source declaration %s.%s", path, name)
		}
		stub.decls[name] = kind
		if kind == token.CONST || kind == token.VAR {
			return g.claim(path + "." + name)
		}
		return nil
	}
	var imports map[string]string
	for _, d := range src.tree.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			if name == "_" {
				continue
			}
			if d.Recv != nil {
				recv := receiverName(d.Recv)
				if recv == "" {
					return fmt.Errorf("invalid receiver for %s", name)
				}
				if err := g.claim(methodKey(path, recv, name)); err != nil {
					return err
				}
				if stub.sourceMethods == nil {
					stub.sourceMethods = make(map[string]sourceMethod)
				}
				if imports == nil {
					imports = src.importPaths(pkg)
				}
				stub.sourceMethods[recv+"."+name] = sourceMethod{src, d, imports}
			} else if name != "init" && d.Body != nil {
				if err := declare(name, token.FUNC); err != nil {
					return err
				}
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					if err := declare(spec.Name.Name, d.Tok); err != nil {
						return err
					}
				case *ast.ValueSpec:
					for _, id := range spec.Names {
						if err := declare(id.Name, d.Tok); err != nil {
							return err
						}
					}
				}
			}
		}
	}
	return nil
}

func (src scriptFile) importPaths(pkg *types.Package) map[string]string {
	imports := make(map[string]string, len(src.tree.Imports))
	for _, spec := range src.tree.Imports {
		p, _ := strconv.Unquote(spec.Path.Value)
		if spec.Name != nil {
			imports[spec.Name.Name] = p
			continue
		}
		name := path.Base(p)
		for _, dep := range pkg.Imports() {
			if dep.Path() == p {
				name = dep.Name()
				break
			}
		}
		imports[name] = p
	}
	return imports
}

type sourceMethod struct {
	file    scriptFile
	decl    *ast.FuncDecl
	imports map[string]string
}

// Interface declarations live in package.go. Copy only the method signature,
// resolving its file-local import aliases without modifying the source AST.
func (m sourceMethod) signature(stub *scriptPackage) string {
	base := m.file.tree.FileStart
	start := m.decl.Name.Pos()
	var out strings.Builder
	for node := range ast.Preorder(m.decl.Type) {
		sel, ok := node.(*ast.SelectorExpr)
		if !ok {
			continue
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok || m.imports[id.Name] == "" {
			continue
		}
		out.Write(m.file.data[start-base : id.Pos()-base])
		out.WriteString(stub.importPkg(id.Name, m.imports[id.Name]))
		start = id.End()
	}
	out.Write(m.file.data[start-base : m.decl.Type.End()-base])
	return out.String()
}

// T, *T and instantiated forms share the same method namespace.
func receiverName(recv *ast.FieldList) string {
	if recv.NumFields() != 1 {
		return ""
	}
	t := recv.List[0].Type
	for {
		switch x := ast.Unparen(t).(type) {
		case *ast.Ident:
			return x.Name
		case *ast.StarExpr:
			t = x.X
		case *ast.IndexExpr:
			t = x.X
		case *ast.IndexListExpr:
			t = x.X
		default:
			return ""
		}
	}
}

// Keep the source value and the Go literal derived from it together. Runtime
// fingerprints must match the exact text seen by the compiler after formatting.
type scriptLiteral struct {
	text, quoted string
}

func sourceLiteral(code string, methods bool) (scriptLiteral, error) {
	if methods {
		formatted, err := format.Source([]byte(code))
		if err != nil {
			return scriptLiteral{}, err
		}
		// A raw literal cannot encode a backquote and drops carriage returns.
		if !strings.ContainsAny(code, "`\r") {
			text := string(formatted)
			return scriptLiteral{text, "`" + text + "`"}, nil
		}
	}
	return scriptLiteral{code, strconv.Quote(code)}, nil
}

// Each Bindings call owns its source maps. Only the compiler package needs
// source text. Its runtime subpackage records the corresponding identities.
func (g *generator) writeSourcePackages(table *bytes.Buffer) error {
	src := table
	if g.split() {
		src = new(bytes.Buffer)
		src.WriteString(`
// Bindings returns native bindings with their script declarations.
func Bindings() ixgo2.Bindings {
	b := ixgenRuntime.Bindings()
`)
	}
	index := 0
	for _, pkg := range slices.Sorted(maps.Keys(g.stubs)) {
		stub := g.stubs[pkg]
		if err := g.emitStorage(pkg, stub); err != nil {
			return err
		}
		stub.finishObjects()
		literal, err := sourceLiteral(stub.String(), stub.objects || len(stub.imports) != 0)
		if err != nil {
			return fmt.Errorf("%s: format script declarations: %w", pkg, err)
		}
		if g.split() {
			fmt.Fprintf(src, "b[%q] = ", pkg)
		} else {
			fmt.Fprintf(src, "%q: ", pkg)
		}
		sources := ixgo2.SourcePackage{"package.go": literal.text}
		fmt.Fprintf(src, "ixgo2.SourcePackage{\"package.go\": %s", literal.quoted)
		for _, name := range slices.Sorted(maps.Keys(stub.files)) {
			embed := stub.files[name]
			sources[name] = embed.content
			fmt.Fprintf(&g.frontend.wrappers, "\n//go:embed %q\nvar ixgenSource%d string\n", embed.name, index)
			fmt.Fprintf(src, ", %q: ixgenSource%d", name, index)
			index++
		}
		for _, name := range slices.Sorted(maps.Keys(stub.inlineFiles)) {
			inline, err := sourceLiteral(stub.inlineFiles[name], true)
			if err != nil {
				return fmt.Errorf("%s: format %s: %w", pkg, name, err)
			}
			sources[name] = inline.text
			fmt.Fprintf(src, ", %q: %s", name, inline.quoted)
		}
		if g.split() {
			fmt.Fprintf(table, "%q: ixgo2.SourceFingerprint(%q),\n", pkg, sources.Fingerprint())
			src.WriteString("}\n")
		} else {
			src.WriteString("},\n")
		}
	}
	if g.split() {
		src.WriteString("return b\n}\n")
		g.frontend.wrappers.WriteString(src.String())
	}
	return nil
}
