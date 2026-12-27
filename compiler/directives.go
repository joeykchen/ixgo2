package compiler

import (
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/joeykchen/ixgo2/internal/buildcfg"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/engine/storage"
	"github.com/joeykchen/ixgo2/internal/gofront"
	"github.com/joeykchen/ixgo2/runtime"
)

// Linkname describes the local declaration and the exact target spelling of
// a two-name //go:linkname directive. Pos points at the directive comment.
type Linkname struct {
	Pos                   token.Pos
	Kind                  ast.ObjKind
	PkgPath, Name, Target string
}

const invalidLinkDeclaration = "//go:linkname must refer to declared function or variable"

// ParseLinkname reads file-local directives in source order. Parse the files
// with parser.ParseComments. No AST object resolution or target import is needed.
// A one-name directive declares no alias and produces no result.
func ParseLinkname(fs *token.FileSet, pkgPath string, files []*ast.File) ([]Linkname, error) {
	var links []Linkname
	for _, file := range files {
		if fs == nil || file == nil {
			return nil, fmt.Errorf("ixgo2: expected a parsed Go file and its file set")
		}
		var decls map[string]ast.ObjKind
		for _, group := range file.Comments {
			for _, comment := range group.List {
				text, ok := directive(comment, "linkname")
				if !ok {
					continue
				}
				pos := comment.Pos()
				if decls == nil {
					if !importsPackage(file, "unsafe") {
						return nil, fmt.Errorf(`%s: //go:linkname only allowed in Go files that import "unsafe"`, fs.Position(pos))
					}
					decls = linkDeclarations(file)
				}
				parts := strings.Fields(text)
				if len(parts) == 1 {
					continue
				}
				if len(parts) != 2 {
					return nil, fmt.Errorf("%s: usage: //go:linkname localname [linkname]", fs.Position(pos))
				}
				kind := decls[parts[0]]
				if kind == ast.Bad {
					return nil, fmt.Errorf("%s: %s", fs.Position(pos), invalidLinkDeclaration)
				}
				links = append(links, Linkname{Pos: pos, Kind: kind, PkgPath: pkgPath, Name: parts[0], Target: parts[1]})
			}
		}
	}
	return links, nil
}

func linkDeclarations(file *ast.File) map[string]ast.ObjKind {
	decls := make(map[string]ast.ObjKind)
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				decls[d.Name.Name] = ast.Fun
			}
		case *ast.GenDecl:
			if d.Tok != token.VAR {
				continue
			}
			for _, spec := range d.Specs {
				for _, id := range spec.(*ast.ValueSpec).Names {
					decls[id.Name] = ast.Var
				}
			}
		}
	}
	return decls
}

// Resolve only declarations in directly imported packages. In particular,
// a directive cannot inspect the process symbol table or open a package.
func (c *compiler) linkNames(pkg *types.Package, files []*ast.File) error {
	links, err := ParseLinkname(c.p.Files, pkg.Path(), files)
	if err != nil {
		return err
	}
	for _, l := range links {
		local := pkg.Scope().Lookup(l.Name)
		if local == nil {
			c.fail(l.Pos, invalidLinkDeclaration)
		}
		if err := c.linkObject(l.Pos, local, l.Target); err != nil {
			return err
		}
	}
	return nil
}

// The boolean separates a missing member of a real import (
// may be supplied by the host) from a missing or invalid package path.
func linkTarget(owner *types.Package, name string) (types.Object, bool) {
	var pkg *types.Package
	for _, p := range owner.Imports() {
		if p != types.Unsafe && strings.HasPrefix(name, p.Path()+".") && (pkg == nil || len(pkg.Path()) < len(p.Path())) {
			pkg = p
		}
	}
	if pkg == nil {
		return nil, false
	}
	sym := name[len(pkg.Path())+1:]
	recv, method, ok := strings.Cut(sym, ".")
	if !ok {
		return pkg.Scope().Lookup(sym), token.IsIdentifier(sym)
	}
	named, pointer := methodReceiver(pkg, recv)
	if pointer {
		recv = recv[2 : len(recv)-1]
	}
	if !token.IsIdentifier(recv) || !token.IsIdentifier(method) {
		return nil, false
	}
	if named != nil {
		for m := range named.Methods() {
			if m.Name() == method && isPointer(m.Signature().Recv().Type()) == pointer {
				return m, true
			}
		}
	}
	return nil, true
}

// Source links and direct host adapters use the same T / (*T) spelling.
func methodReceiver(pkg *types.Package, name string) (*types.Named, bool) {
	ptr := strings.HasPrefix(name, "(*") && strings.HasSuffix(name, ")")
	if ptr {
		name = name[2 : len(name)-1]
	}
	obj, ok := pkg.Scope().Lookup(name).(*types.TypeName)
	if !ok || obj.IsAlias() {
		return nil, ptr
	}
	named, _ := obj.Type().(*types.Named)
	return named, ptr
}

func (c *compiler) linkObject(pos token.Pos, local types.Object, name string) error {
	target, imported := linkTarget(local.Pkg(), name)
	link := c.linkFuncs[name]
	// A host override still requires a direct import. Without an override,
	// a missing target follows the ordinary function or variable diagnostic.
	if !imported && link != nil {
		c.fail(pos, "unresolved link target %s", name)
	}
	_, fn := c.funcs[local]
	_, global := c.globals[local]
	if fn || global || c.hosts[local].address != nil {
		c.fail(pos, "duplicate link for %s", local.Name())
	}
	h, _ := c.resolveHost(target)
	if h.linked != nil {
		h = *h.linked
	}
	h.Origin.Linked = true
	switch l := local.(type) {
	case *types.Func:
		sig := l.Signature()
		if target != nil {
			f, ok := target.(*types.Func)
			if !ok || !linkSignature(sig, f.Signature()) {
				break
			}
		}
		if link != nil {
			// All aliases of a host-only name must agree on its shape.
			if link.signature != nil && !linkSignature(sig, link.signature) {
				break
			}
			if link.direct != nil {
				link.signature = sig
				c.funcs[l] = c.addFunction(l.Name(), pos)
				c.directWrapper(pos, l, link.direct, engine.HostOrigin{Name: name, External: true, Linked: true})
				return nil
			}
			h = link.declaredHost
		} else if target == nil {
			c.missingBody(l)
		} else if id, compiled := c.lookupFunction(target); compiled && h.Call == nil {
			c.funcs[l] = id
			return nil
		}
		if h.Call != nil {
			id := c.addFunction(l.Name(), pos)
			c.funcs[l] = id
			c.newEmitter(id).wrapper(pos, h, sig)
			return nil
		}
	case *types.Var:
		if target == nil {
			c.fail(pos, "unresolved link target %s", name)
		}
		if link != nil {
			break
		}
		for _, init := range c.info.InitOrder {
			if slices.Contains(init.Lhs, l) {
				return fmt.Errorf("duplicated definition of symbol %s, from %s and %s", name, l.Pkg().Name(), target.Pkg().Name())
			}
		}
		if types.Identical(local.Type(), target.Type()) {
			if h.address != nil {
				c.hosts[local] = h
				return nil
			}
			if i, ok := c.globals[target]; ok {
				c.globals[local] = i
				return nil
			}
		}
	}
	c.fail(pos, "incompatible link %s to %s", local.Name(), name)
	return nil
}

// A method's receiver is the first ordinary argument of the local stub.
func linkSignature(local, remote *types.Signature) bool {
	if local.TypeParams().Len() != 0 || gofront.TypeParamCount(remote) != 0 {
		return false
	}
	return local.Variadic() == remote.Variadic() &&
		linkTuple(local.Params(), remote.Params(), remote.Recv()) &&
		linkTuple(local.Results(), remote.Results(), nil)
}

func linkTuple(local, remote *types.Tuple, recv *types.Var) bool {
	offset := 0
	if recv != nil {
		if local.Len() == 0 || !linkType(local.At(0).Type(), recv.Type()) {
			return false
		}
		offset = 1
	}
	if local.Len() != remote.Len()+offset {
		return false
	}
	for i := range remote.Len() {
		if !linkType(local.At(i+offset).Type(), remote.At(i).Type()) {
			return false
		}
	}
	return true
}

// Separate packages can mirror a private record. Accept only matching
// value layouts, including field names, with at most one outer pointer.
// Other types, including nested pointers and callbacks, must be identical.
func linkType(a, b types.Type) bool {
	if types.Identical(a, b) {
		return true
	}
	if x, ok := types.Unalias(a).(*types.Pointer); ok {
		y, ok := types.Unalias(b).(*types.Pointer)
		if !ok {
			return false
		}
		a, b = x.Elem(), y.Elem()
	}
	x, ok := a.Underlying().(*types.Struct)
	y, bok := b.Underlying().(*types.Struct)
	if !ok || !bok || x.NumFields() != y.NumFields() {
		return false
	}
	for i := range x.NumFields() {
		l, r := x.Field(i), y.Field(i)
		if l.Name() != r.Name() || l.Embedded() != r.Embedded() || x.Tag(i) != y.Tag(i) || !types.Identical(l.Type(), r.Type()) {
			return false
		}
	}
	return true
}

type linkFunc struct {
	direct runtime.DirectFunc
	declaredHost
}

func (c *compiler) addLinkFunc(name string, value any) error {
	j := strings.LastIndexByte(name, '.')
	if j <= 0 || !token.IsIdentifier(name[j+1:]) {
		return fmt.Errorf("invalid link target %q", name)
	}
	link := &linkFunc{}
	if fn, ok := value.(runtime.DirectFunc); ok {
		if fn == nil {
			return fmt.Errorf("nil direct link %q", name)
		}
		link.direct = fn
	} else {
		h, err := bindFunc(name, value)
		if err != nil {
			return err
		}
		if h.Call == nil {
			return fmt.Errorf("unsupported direct link %q", name)
		}
		h.Origin.Linked = true
		link.declaredHost = h
	}
	if c.linkFuncs == nil {
		c.linkFuncs = make(map[string]*linkFunc)
	}
	c.linkFuncs[name] = link
	return nil
}

type embedPattern struct {
	text string
	pos  token.Pos
}

func directive(comment *ast.Comment, name string) (string, bool) {
	rest, ok := strings.CutPrefix(comment.Text, "//go:"+name)
	return rest, ok && (rest == "" || rest[0] == ' ' || rest[0] == '\t')
}

func importsPackage(file *ast.File, name string) bool {
	for _, imp := range file.Imports {
		if importPath(imp) == name {
			return true
		}
	}
	return false
}

func (c *compiler) embed(file *ast.File, assets fs.FS, pkg *types.Package) map[*ast.Ident]engine.EmbeddedFile {
	if len(file.Comments) == 0 {
		return nil
	}
	var files map[*ast.Ident]engine.EmbeddedFile
	imported := importsPackage(file, "embed")
	targets := embedTargets(file)
	for _, group := range file.Comments {
		var patterns []embedPattern
		var pos token.Pos
		for _, comment := range group.List {
			rest, ok := directive(comment, "embed")
			if !ok {
				continue
			}
			pos = comment.Pos() + 2
			patterns = c.embedPatterns(patterns, comment, rest)
		}
		if len(patterns) == 0 {
			continue
		}
		x := targets[group]
		switch {
		case x == nil:
			c.fail(pos, "misplaced go:embed directive")
		case !imported:
			c.fail(pos, "go:embed only allowed in Go files that import \"embed\"")
		case len(x.Names) != 1:
			c.fail(pos, "go:embed cannot apply to multiple vars")
		case len(x.Values) != 0:
			c.fail(pos, "go:embed cannot apply to var with initializer")
		}
		name := x.Names[0]
		v := c.info.Defs[name]
		tree := types.Identical(v.Type(), pkg.Scope().Lookup("FS").Type())
		if !tree && !embedType(v.Type()) {
			c.fail(name.Pos(), "go:embed cannot apply to var of type %s", v.Type())
		}
		if assets == nil {
			c.fail(pos, "go:embed requires a filesystem supplied to CompileFilesWithEmbed")
		}
		data := c.embedData(assets, patterns, v, tree)
		if name.Name != "_" {
			if files == nil {
				files = make(map[*ast.Ident]engine.EmbeddedFile)
			}
			files[name] = data
		}
	}
	return files
}

func embedTargets(file *ast.File) map[*ast.CommentGroup]*ast.ValueSpec {
	targets := make(map[*ast.CommentGroup]*ast.ValueSpec)
	for _, d := range file.Decls {
		v, ok := d.(*ast.GenDecl)
		if !ok || v.Tok != token.VAR {
			continue
		}
		if !v.Lparen.IsValid() && v.Doc != nil {
			targets[v.Doc] = v.Specs[0].(*ast.ValueSpec)
		}
		for _, spec := range v.Specs {
			x := spec.(*ast.ValueSpec)
			if x.Doc != nil {
				targets[x.Doc] = x
			}
		}
	}
	return targets
}

func embedType(t types.Type) bool {
	switch u := t.Underlying().(type) {
	case *types.Basic:
		return u.Kind() == types.String
	case *types.Slice:
		return types.Identical(u.Elem().Underlying(), types.Typ[types.Uint8])
	}
	return false
}

func (c *compiler) embedPatterns(list []embedPattern, comment *ast.Comment, s string) []embedPattern {
	s = strings.TrimLeftFunc(s, unicode.IsSpace)
	if s == "" {
		c.fail(comment.Pos()+2, "go:embed requires a pattern")
	}
	for ; s != ""; s = strings.TrimLeftFunc(s, unicode.IsSpace) {
		pos := comment.End() - token.Pos(len(s))
		var pattern string
		switch s[0] {
		case '"', '`':
			q, err := strconv.QuotedPrefix(s)
			if err != nil {
				c.fail(pos, "invalid quoted string in //go:embed")
			}
			pattern, err = strconv.Unquote(q)
			s = s[len(q):]
			if err != nil || s != "" && s[0] != ' ' && s[0] != '\t' {
				c.fail(pos, "invalid quoted string in //go:embed")
			}
		default:
			n := strings.IndexFunc(s, unicode.IsSpace)
			if n < 0 {
				n = len(s)
			}
			pattern, s = s[:n], s[n:]
		}
		list = append(list, embedPattern{pattern, pos})
	}
	return list
}

func (c *compiler) embedData(assets fs.FS, patterns []embedPattern, target types.Object, many bool) engine.EmbeddedFile {
	files := map[string]string{}
	var data string
	for _, p := range patterns {
		glob, all := strings.CutPrefix(p.text, "all:")
		if _, err := path.Match(glob, ""); err != nil || glob == "." || !fs.ValidPath(glob) || strings.Contains(glob, "\\") {
			c.fail(p.pos, "pattern %s: invalid pattern syntax", p.text)
		}
		matched := false
		err := walkEmbed(assets, ".", glob, all, false, func(name string) {
			matched = true
			if _, seen := files[name]; seen {
				return
			}
			if !many && len(files) > 0 {
				c.fail(target.Pos(), "invalid go:embed: multiple files for type %s", target.Type())
			}
			b, err := fs.ReadFile(assets, name)
			if err != nil {
				c.fail(target.Pos(), "go:embed %s: %v", name, err)
			}
			data = string(b)
			files[name] = data
		})
		if err != nil {
			c.fail(p.pos, "pattern %s: %v", p.text, err)
		}
		if !matched {
			c.fail(p.pos, "pattern %s: no matching files found", p.text)
		}
	}
	if !many {
		return engine.EmbeddedFile{Data: data}
	}
	return engine.EmbeddedFile{Tree: storage.NewEmbeddedFS(files)}
}

// Resolve one component at a time to avoid traversing a symlink in an
// intermediate directory. An empty pattern recurses below a matched directory.
func walkEmbed(assets fs.FS, dir, pattern string, all, nested bool, add func(string)) error {
	part, rest, _ := strings.Cut(pattern, "/")
	var entries []fs.DirEntry
	if part != "" && !strings.ContainsAny(part, "*?[") {
		info, err := fs.Lstat(assets, path.Join(dir, part))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		entries = []fs.DirEntry{fs.FileInfoToDirEntry(info)}
	} else {
		var err error
		entries, err = fs.ReadDir(assets, dir)
		if err != nil {
			return err
		}
	}
	for _, e := range entries {
		if part == "" {
			if !all && (strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "_")) {
				continue
			}
		} else if match, _ := path.Match(part, e.Name()); !match {
			continue
		}
		name := path.Join(dir, e.Name())
		// Recursive collection skips nested modules, even with all:. A
		// wildcard can cross one without matching the rest of the pattern.
		child := nested
		if e.IsDir() && !child {
			var err error
			child, err = buildcfg.IsModuleDir(assets, name)
			if err != nil {
				return err
			}
			if child && part == "" {
				continue
			}
		}
		if child && rest == "" {
			return fmt.Errorf("cannot embed %s: in different module", name)
		}
		switch {
		case e.IsDir():
			if err := walkEmbed(assets, name, rest, all, child, add); err != nil {
				return err
			}
		case e.Type().IsRegular() && rest == "":
			add(name)
		case e.Type()&fs.ModeSymlink != 0 && part != "":
			return fmt.Errorf("cannot embed symlink %s", name)
		}
	}
	return nil
}
