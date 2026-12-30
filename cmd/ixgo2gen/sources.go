package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/cmd/ixgo2gen/internal/loader"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"golang.org/x/mod/module"
)

type scriptPackage struct {
	strings.Builder
	pkgName         string
	imports         map[string]string
	files           map[string]scriptFile
	literals        []string
	decls           map[string]token.Token
	sourceMethods   map[string]sourceMethod
	objects, unwrap bool
	unwrapSlice     bool
	owners          map[string]types.Object // script receiver to Go value owner, nil for method grants
	wrapped         map[string]bool         // emitted pointer and interface result wrappers
	storage         map[string]*storagePlan
	handles         map[string]*ixgo2.NativeHandle
	nativeValues    map[string]*valuePlan
	records         map[string]string
	direct          map[string]map[string]bool // method grants on native receivers, across groups
	methods         map[string]*scriptMethod
	interfaces      map[string]scriptInterface
	callbacks       map[string]*scriptCallback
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
	alias := importAlias(base, s.imports)
	s.imports[alias] = pkgPath
	return alias
}

func importAlias(base string, imports map[string]string) string {
	alias := base
	for i := 1; imports[alias] != ""; i++ {
		alias = fmt.Sprintf("%s%d", base, i)
	}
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

type scriptFile struct {
	embed string // host-relative path, empty for inline sources
	data  []byte
}

// Extension scripts and adapters share one plan and position table.
func (g *generator) hostFile(root fs.FS, name string) (loader.File, *token.FileSet, error) {
	if p := g.extension; p != nil {
		return p.files[name], p.positions, nil
	}
	fset := token.NewFileSet()
	src, err := loader.Read(fset, root, name, nil)
	return src, fset, err
}

// Sources relative to the host use go:embed. Sources from the native package
// are included as Go literals and can already have been read during discovery.
func (g *generator) addSources(pkg *types.Package, group packageBindings, root fs.FS, index *loader.Index) error {
	files := slices.Concat(group.Sources, group.SourceFiles)
	if len(files) == 0 {
		return nil
	}
	stub, err := g.sourcePackage(pkg)
	if err != nil {
		return err
	}
	if stub.files == nil {
		stub.files = make(map[string]scriptFile, len(files))
	}
	for i, file := range files {
		name := path.Base(file)
		if _, exists := stub.files[name]; exists || name == "package.go" {
			return fmt.Errorf("%s: duplicate source filename %q", pkg.Path(), name)
		}
		var src loader.File
		var embed string
		if i < len(group.Sources) {
			embed = file
			src, _, err = g.hostFile(root, file)
		} else {
			src, err = index.Script(group.Path, file)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", pkg.Path(), err)
		}
		if src.Tree.Name.Name != pkg.Name() {
			return fmt.Errorf("%s: %s: expected script package %s, found %s", pkg.Path(), file, pkg.Name(), src.Tree.Name.Name)
		}
		if err := g.indexSource(stub, pkg, src); err != nil {
			return fmt.Errorf("%s: %s: %w", pkg.Path(), file, err)
		}
		if embed != "" {
			if err := g.claim("source:" + file); err != nil {
				return fmt.Errorf("%s: %w", pkg.Path(), err)
			}
		}
		stub.files[name] = scriptFile{embed, src.Data}
	}
	if len(group.Sources) != 0 {
		g.frontend.importInit("embed")
	}
	return nil
}

// Methods share generated keys. Package functions may wrap native calls.
func (g *generator) indexSource(stub *scriptPackage, pkg *types.Package, src loader.File) error {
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
	for _, d := range src.Tree.Decls {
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
					imports = sourceImports(src, pkg)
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

func sourceImports(src loader.File, pkg *types.Package) map[string]string {
	imports := make(map[string]string, len(src.Tree.Imports))
	for _, spec := range src.Tree.Imports {
		name, p := sourceImportName(spec, pkg)
		// A guessed package name must never hide an explicit alias or
		// prevent recognition of the runtime's static host adapters.
		if validPackageName(name) && (spec.Name != nil || p == runtimePath || imports[name] == "") {
			imports[name] = p
		}
	}
	return imports
}

func sourceImportName(spec *ast.ImportSpec, pkg *types.Package) (name, importPath string) {
	importPath, _ = strconv.Unquote(spec.Path.Value)
	if spec.Name != nil {
		return spec.Name.Name, importPath
	}
	if pkg == nil {
		// Local adapters may import packages that cannot be built yet.
		// For paths like math/rand/v2 the conventional name is rand.
		prefix, _, _ := module.SplitPathVersion(importPath)
		return path.Base(prefix), importPath
	}
	for _, dep := range pkg.Imports() {
		if dep.Path() == importPath {
			return dep.Name(), importPath
		}
	}
	return path.Base(importPath), importPath
}

type sourceMethod struct {
	file    loader.File
	decl    *ast.FuncDecl
	imports map[string]string
}

// Interface declarations live in package.go. Copy only the method signature,
// resolving its file-local import aliases without modifying the source AST.
func (m sourceMethod) signature(stub *scriptPackage) string {
	base := m.file.Tree.FileStart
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
		out.Write(m.file.Data[start-base : id.Pos()-base])
		out.WriteString(stub.importPkg(id.Name, m.imports[id.Name]))
		start = id.End()
	}
	out.Write(m.file.Data[start-base : m.decl.Type.End()-base])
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

// Runtime fingerprints must match the exact bytes seen by the compiler.
func sourceLiteral(code []byte, methods bool) (text []byte, quoted string, err error) {
	if methods {
		formatted, err := format.Source(code)
		if err != nil {
			return nil, "", err
		}
		// A raw literal cannot encode a backquote and drops carriage returns.
		if !bytes.ContainsAny(code, "`\r") {
			return formatted, "`" + string(formatted) + "`", nil
		}
	}
	return code, strconv.Quote(string(code)), nil
}

// Each Bindings call owns its source maps. Only the compiler package needs
// source text. Its runtime subpackage records the corresponding identities.
func (g *generator) writeSourcePackages(table *bytes.Buffer) error {
	split := g.split()
	src := table
	prefix, suffix := "%q: ", ",\n"
	if split {
		prefix, suffix = "b[%q] = ", "\n"
		src = new(bytes.Buffer)
		src.WriteString(`
// Bindings returns native bindings with their script declarations.
func Bindings() ixgo2.Bindings {
	b := ixgenRuntime.Bindings()
`)
	}
	var sliceHelper []byte
	index := 0
	for _, pkg := range slices.Sorted(maps.Keys(g.stubs)) {
		stub := g.stubs[pkg]
		if err := g.emitStorage(pkg, stub); err != nil {
			return err
		}
		stub.finishObjects()
		if len(stub.literals) != 0 {
			slices.Sort(stub.literals)
			fmt.Fprintln(src, "for _, c := range []struct{name string; value any}{")
			for row := range slices.Chunk(stub.literals, 4) {
				fmt.Fprintln(src, strings.Join(row, ",")+",")
			}
			fmt.Fprintf(src, "} { b[%q+c.name] = c.value }\n", pkg+".")
		}
		for _, name := range slices.Sorted(maps.Keys(stub.handles)) {
			fmt.Fprintf(src, prefix, pkg+"."+name)
			writeHandle(src, stub.handles[name])
			src.WriteString("}" + suffix)
		}
		for _, name := range slices.Sorted(maps.Keys(stub.records)) {
			fmt.Fprintf(src, prefix, pkg+"."+name)
			fmt.Fprint(src, stub.records[name])
			src.WriteString(suffix)
		}
		for _, name := range slices.Sorted(maps.Keys(stub.nativeValues)) {
			v, key := stub.nativeValues[name], pkg+"."+name
			wrapped := v.wrapped
			if split {
				fmt.Fprintf(table, "%q:%s,\n", key, wrapped)
				wrapped = fmt.Sprintf("b[%q]", key)
			}
			fmt.Fprintf(src, prefix, key)
			v.write(src)
			fmt.Fprintf(src, ".Bind(%s)", wrapped)
			src.WriteString(suffix)
		}
		if stub.Len() == 0 && len(stub.files) == 0 && len(stub.imports) == 0 && stub.pkgName == path.Base(pkg) {
			continue
		}
		text, decl, err := sourceLiteral([]byte(stub.String()), stub.objects || len(stub.imports) != 0)
		if err != nil {
			return fmt.Errorf("%s: format script declarations: %w", pkg, err)
		}
		// Every virtual package needs a private declaration. Share its source
		// as a Go constant and fingerprint the same bytes as the compiler.
		if stub.unwrapSlice {
			if sliceHelper == nil {
				var literal string
				sliceHelper, literal, err = sourceLiteral([]byte(unwrapSliceValue), true)
				if err != nil {
					return err
				}
				fmt.Fprintf(&g.frontend.wrappers, "\nconst ixgenSliceHelper = %s\n", literal)
			}
			decl += " + ixgenSliceHelper"
			text = append(text, sliceHelper...)
		}
		var sources ixgo2.SourcePackage
		if split {
			sources = ixgo2.SourcePackage{"package.go": string(text)}
		}
		fmt.Fprintf(src, prefix, pkg)
		fmt.Fprintf(src, "ixgo2.SourcePackage{\"package.go\": %s", decl)
		for _, name := range slices.Sorted(maps.Keys(stub.files)) {
			file := stub.files[name]
			var expr string
			if file.embed != "" {
				expr = fmt.Sprintf("ixgenSource%d", index)
				fmt.Fprintf(&g.frontend.wrappers, "\n//go:embed %q\nvar %s string\n", file.embed, expr)
				index++
			} else {
				file.data, expr, err = sourceLiteral(file.data, true)
				if err != nil {
					return fmt.Errorf("%s: format %s: %w", pkg, name, err)
				}
			}
			if split {
				sources[name] = string(file.data)
			}
			fmt.Fprintf(src, ", %q: %s", name, expr)
		}
		if split {
			fmt.Fprintf(table, "%q: ixgo2.SourceFingerprint(%q),\n", pkg, sources.Fingerprint())
		}
		src.WriteString("}" + suffix)
	}
	if split {
		src.WriteString("return b\n}\n")
		g.frontend.wrappers.WriteString(src.String())
	}
	return nil
}
