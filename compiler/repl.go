package compiler

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/scanner"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/typekey"
	"github.com/joeykchen/ixgo2/runtime"
)

// Repl evaluates Go declarations, statements and expressions. Evaluations
// share script globals but never rerun earlier commands or initializers.
type Repl struct {
	types        replTypes
	imports      []string
	loaded       map[string]bool
	Options      Options
	Budget       int
	bindings     runtime.Bindings
	filename     string
	declarations string
	globals      map[string]engine.Reg
	instance     *runtime.Instance
	program      *runtime.Program // Last successful installation, including during initializer callbacks.
}

func NewRepl(bindings runtime.Bindings) *Repl {
	return &Repl{bindings: bindings, filename: "repl.go", Budget: engine.DefaultBudget, globals: map[string]engine.Reg{}}
}

func (r *Repl) SetFileName(name string)     { r.filename = name }
func (r *Repl) Instance() *runtime.Instance { return r.instance }

// Program returns the latest declarations. Calling New initializes them
// in a fresh instance, without replaying interactive statements.
func (r *Repl) Program() *runtime.Program { return r.program }
func (r *Repl) Source() string            { return assembleSource(r.imports, r.declarations) }

type replStep struct {
	types         stepTypes
	imports       []string
	prior, loaded map[string]bool
	globals       map[string]engine.Reg
	globalCount   int // Includes unnamed slots reachable from failed initializers.
	start         token.Pos
	entry         *ast.FuncDecl
	expr          ast.Expr
	fn            *engine.Function
	names         []string
	exact         constant.Value
}

// Adding an import can change the order in which packages are compiled.
// Reuse the same global index for every earlier declaration.
func (s *replStep) bindGlobal(obj types.Object, next int) engine.Reg {
	key := obj.Pkg().Path() + "." + obj.Name()
	if id, ok := s.globals[key]; ok {
		return id
	}
	s.globals[key] = engine.Reg(next)
	return engine.Reg(next)
}

func (s *replStep) priorInit(pkg *types.Package, pos token.Pos) bool {
	if s == nil {
		return false
	}
	if pkg.Path() == scriptPath {
		return pos < s.start
	}
	return s.prior[pkg.Path()]
}

func (s *replStep) prepare(files *token.FileSet, pkg *types.Package, info *types.Info) error {
	s.loaded[pkg.Path()] = true
	if pkg.Path() == scriptPath && s.expr != nil {
		if err := types.CheckExpr(files, pkg, s.expr.Pos(), s.expr, info); err != nil {
			return err
		}
		tv := info.Types[s.expr]
		if tv.IsType() || tv.IsBuiltin() {
			return fmt.Errorf("expected a value or a call")
		}
		// Keep constants outside the machine int range in go/constant.
		// They have no runtime effects, and cannot be lowered to a Go int.
		if tv.Type == types.Typ[types.UntypedInt] && tv.Value != nil {
			if n, ok := constant.Int64Val(tv.Value); !ok || int64(int(n)) != n {
				s.exact = tv.Value
				s.expr = nil
				return nil
			}
		}
		s.entry.Body.List = []ast.Stmt{&ast.ExprStmt{X: s.expr}}
	}
	return nil
}

func (s *replStep) expression(b *emitter) {
	pos := s.expr.Pos()
	exprs := []ast.Expr{s.expr}
	args := b.callArgs(exprs)
	vars := make([]*types.Var, len(args))
	dst := b.reserve(pos, len(args))
	for j, v := range args {
		typ := types.Default(b.argumentType(exprs, j))
		s.names = append(s.names, types.TypeString(typ, func(p *types.Package) string { return p.Name() }))
		switch {
		case v.Kind == engine.PointerKind || v.Kind == engine.Structure:
			v = b.printArgument(pos, typ, v)
			typ = types.Universe.Lookup("any").Type()
		case v.Kind.ScriptOnly():
			b.fail(pos, "unsupported expression result %s", typ)
		}
		vars[j] = types.NewVar(pos, nil, "", typ)
		b.addResult(pos, typ)
		b.move(pos, dst+engine.Reg(j), v.Index, v.Kind)
	}
	b.results = types.NewTuple(vars...)
	b.emit(pos, engine.OpReturn, dst, 0, 0)
	b.f.BodyEnd = b.pc()
	b.finish(s.expr.End())
}

func firstToken(src string) token.Token {
	var scan scanner.Scanner
	file := token.NewFileSet().AddFile("", -1, len(src))
	scan.Init(file, []byte(src), func(token.Position, string) {}, 0)
	_, tok, _ := scan.Scan()
	return tok
}

// Merge whole import groups, keeping aliases independent. A failed
// import must not change the next input's file scope.
func (s *replStep) addImports(filename, src string) error {
	f, err := parser.ParseFile(token.NewFileSet(), filename, "package main\n"+src, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	for _, decl := range f.Decls {
		if d, ok := decl.(*ast.GenDecl); !ok || d.Tok != token.IMPORT {
			return fmt.Errorf("expected only imports")
		}
	}
	return s.mergeImports(f.Imports)
}

func (s *replStep) mergeImports(imports []*ast.ImportSpec) error {
	for _, imp := range imports {
		if imp == nil || imp.Path == nil {
			return fmt.Errorf("missing import path")
		}
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return err
		}
		spec := strconv.Quote(path)
		if imp.Name != nil {
			if name := imp.Name.Name; name != "." && !token.IsIdentifier(name) {
				return fmt.Errorf("invalid import alias %q", name)
			}
			spec = imp.Name.Name + " " + spec
		}
		if !slices.Contains(s.imports, spec) {
			s.imports = append(s.imports, spec)
		}
	}
	return nil
}

func (r *Repl) parse(s *replStep, src string, tok token.Token) (*token.FileSet, *ast.File, string, error) {
	fs := token.NewFileSet()
	if tok == token.IMPORT {
		if err := s.addImports(r.filename, src); err != nil {
			return nil, nil, "", err
		}
	}
	prefix := assembleSource(s.imports, r.declarations)

	parse := func(code string) (*ast.File, error) {
		s.start = token.Pos(fs.Base() + len(prefix))
		return parser.ParseFile(fs, r.filename, prefix+code+"\n", parser.SkipObjectResolution)
	}
	if tok == token.IMPORT {
		f, err := parse("")
		return fs, f, "", err
	}
	if tok == token.TYPE || tok == token.CONST || tok == token.VAR || tok == token.FUNC {
		f, err := parse(src)
		if err == nil || tok != token.FUNC {
			return fs, f, src + "\n", err
		}
	}
	const wrapper = "func _(){\n"
	block := wrapper + src + "\n}"
	f, err := parse(block)
	if err != nil {
		return nil, nil, "", err
	}
	entry, ok := f.Decls[len(f.Decls)-1].(*ast.FuncDecl)
	if !ok || entry.Pos() != s.start || entry.Body == nil || entry.End() != s.start+token.Pos(len(block)) {
		return nil, nil, "", fmt.Errorf("invalid statement block")
	}
	s.entry = entry
	if list := s.entry.Body.List; len(list) == 1 {
		switch v := list[0].(type) {
		case *ast.AssignStmt:
			if v.Tok == token.DEFINE {
				off := fs.File(v.TokPos).Offset(v.TokPos) - len(prefix) - len(wrapper)
				return r.parse(s, "var "+src[:off]+src[off+1:], token.VAR)
			}
		case *ast.ExprStmt:
			s.expr = v.X
			s.entry.Body.List = nil
		}
	}
	return fs, f, "", nil
}

// Eval returns the leading token and alternating result values and Go type names.
// A failed compilation leaves the previous declarations intact. Executed writes
// and host effects survive errors. A budget overrun cancels the current input.
func (r *Repl) Eval(src string) (token.Token, []any, error) {
	return r.EvalWithImports(src)
}

// EvalWithImports evaluates lowered Go input and its required imports as a
// single step. A compilation error leaves the previous import scope intact.
func (r *Repl) EvalWithImports(src string, imports ...*ast.ImportSpec) (token.Token, []any, error) {
	tok := firstToken(src)
	if r.Budget < 1 {
		return tok, nil, fmt.Errorf("REPL budget must be positive")
	}
	if tok == token.EOF {
		return tok, nil, nil
	}
	s := &replStep{
		globals: maps.Clone(r.globals), globalCount: engine.SessionGlobalCount(r.instance),
		imports: slices.Clip(r.imports), prior: r.loaded, loaded: make(map[string]bool),
	}
	if err := s.mergeImports(imports); err != nil {
		return tok, nil, err
	}
	fs, file, decl, err := r.parse(s, src, tok)
	if err != nil {
		return tok, nil, err
	}
	s.setupTypes(r)
	opt := r.Options
	opt.AllowUnused = true
	p, err := opt.compileStep(fs, []*ast.File{file}, r.bindings, s)
	if err != nil {
		return tok, nil, err
	}
	if err := r.install(p, s, decl); err != nil {
		return tok, nil, err
	}
	if s.exact != nil {
		return tok, []any{constant.Val(s.exact), types.Typ[types.UntypedInt].Name()}, nil
	}
	if s.fn == nil {
		return tok, nil, nil
	}
	f := engine.NewFunc(r.instance, s.fn)
	f.Budget = r.Budget
	val, err := f.Call()
	if err != nil {
		f.Cancel()
		return tok, nil, err
	}
	var out []any
	for j, v := range val.Results() {
		out = append(out, v.Interface(), s.names[j])
	}
	return tok, out, nil
}

func assembleSource(imports []string, decls string) string {
	if len(imports) == 0 {
		return "package main\n" + decls
	}
	return "package main\nimport (\n" + strings.Join(imports, "\n") + "\n)\n" + decls
}

// A session keeps signature IDs and any reflection views reached by
// boxing. Neither the checker nor compiled method bodies belong here.
type replTypes struct {
	ids   map[string]int
	boxed map[int]runtime.Type // Presence records boxing even without reflection.
	last  int
}

type stepType struct {
	id        int
	fromInput bool // The signature depends on a type declared by this input.
}

type stepMethod struct {
	receiver *engine.DynamicType
	key      engine.MethodKey
}

type stepTypes struct {
	session *replTypes
	pending map[string]stepType
	methods []stepMethod
	base    token.Pos
	cache   map[types.Type]stepType
	locals  map[*types.TypeName]localType
}

func (s *replStep) setupTypes(r *Repl) {
	s.types = stepTypes{
		session: &r.types,
		base:    s.start - token.Pos(len(r.declarations)),
		cache:   make(map[types.Type]stepType),
	}
}

// Stage only new signatures. A failed compile discards the step without
// copying the session registry or retaining any go/types objects.
func (s *stepTypes) intern(name string, fromInput bool) stepType {
	if id := s.session.ids[name]; id != 0 {
		return stepType{id: id}
	}
	if t := s.pending[name]; t.id != 0 {
		return t
	}
	if s.pending == nil {
		s.pending = make(map[string]stepType)
	}
	t := stepType{id: s.session.last + len(s.pending) + 1, fromInput: fromInput}
	s.pending[name] = t
	return t
}

func (c *compiler) replType(t types.Type) stepType {
	t = types.Unalias(t)
	s := &c.step.types
	if typ := s.cache[t]; typ.id != 0 {
		return typ
	}
	var fromInput bool
	key := typekey.Writer{Qualify: func(k *typekey.Writer, obj *types.TypeName) {
		if c.replQualifier(k, obj) {
			fromInput = true
		}
	}}
	key.Add(t)
	typ := s.intern(key.String(), fromInput)
	s.cache[t] = typ
	return typ
}

func (s *replStep) declares(obj types.Object) bool {
	return s != nil && obj.Pkg() != nil && obj.Pkg().Path() == scriptPath && obj.Pos() >= s.start
}

// Imports shift all declarations together. Use offsets within that block
// for local names and report dependencies on this input, including
// those reached through enclosing generic type arguments.
func (c *compiler) replQualifier(k *typekey.Writer, obj *types.TypeName) bool {
	pkg := obj.Pkg()
	fmt.Fprintf(k, "%q", pkg.Path())
	fromInput := c.step.declares(obj)
	if obj.Parent() == pkg.Scope() {
		return fromInput
	}
	s := &c.step.types
	if pkg.Path() != scriptPath {
		f := c.p.Files.File(obj.Pos())
		fmt.Fprintf(k, "@%q:%d", f.Name(), f.Offset(obj.Pos()))
	} else {
		fmt.Fprintf(k, "@%d", obj.Pos()-s.base)
	}
	locals := c.localTypes
	if locals == nil {
		locals = s.locals
	}
	for _, arg := range locals[obj].outer {
		t := c.replType(arg)
		fromInput = fromInput || t.fromInput
		fmt.Fprintf(k, "/%d", t.id)
	}
	return fromInput
}

// Earlier statements can leave a type in a live interface or reflect.Value.
// Refresh its methods and any adapters needed for the first time.
func (c *compiler) refreshREPLTypes(pkg *types.Package) {
	before := c.step.types.session.boxed
	if len(before) == 0 {
		return
	}
	refresh := func(obj types.Object, typ types.Type) {
		if _, ok := before[c.typeID(typ)]; ok {
			c.descriptor(obj.Pos(), typ)
		}
	}
	for _, name := range pkg.Scope().Names() {
		switch obj := pkg.Scope().Lookup(name).(type) {
		case *types.TypeName:
			if n, ok := obj.Type().(*types.Named); ok && !obj.IsAlias() && n.TypeParams().Len() == 0 {
				refresh(obj, n)
				refresh(obj, types.NewPointer(n))
			}
		case *types.Func:
			if sig := obj.Signature(); c.localTypes != nil && sig.TypeParams().Len() == 0 {
				refresh(obj, sig)
			}
		}
	}
}

// InspectSymbol looks up a declaration after a successful evaluation.
// With ExposeMethods enabled, values are exact constants, Type descriptors,
// live global addresses or *Func handles. A declaration can exist without
// a usable runtime value, e.g. an uninstantiated generic. Only a missing
// declaration has a zero Symbol.
func (r *Repl) InspectSymbol(name string) (runtime.Symbol, any, bool) {
	p := r.Program()
	sym, ok := p.GetSymbol(name)
	if !ok {
		return runtime.Symbol{}, nil, false
	}
	var v any
	switch sym.Kind {
	case token.CONST:
		v, ok = p.Const(name)
	case token.TYPE:
		v, ok = p.Type(name)
	case token.VAR:
		v, ok = r.instance.GlobalAddr(name)
	case token.FUNC:
		// A declaration without a body survives removal of its binding.
		code := engine.CodeOf(p)
		key := code.Symbols.Key(name)
		id, found := code.Names[key]
		if !found || code.Symbols.Externals[id] && r.bindings[key] == nil {
			return sym, nil, false
		}
		f, err := engine.BindFunction(r.instance, code.Funcs[id])
		if err != nil {
			return sym, nil, false
		}
		f.Budget = r.Budget
		v = f
	}
	return sym, v, ok
}

// An escaped box uses the previous program's methods when available.
// For first-time boxes its own descriptor is the fallback, even before
// the next Eval. Remove any methods installed by the failed declaration.
func (s *stepTypes) rollbackMethods() {
	for _, m := range s.methods {
		d := m.receiver
		delete(d.Methods, m.key)
		if d.ReflectInfo != nil {
			d.Listed = slices.DeleteFunc(d.Listed, func(method engine.ReflectedMethod) bool {
				return method.Name == m.key.ID
			})
		}
	}
}

func (s *stepTypes) publish(dynamic map[int]*engine.DynamicType, commit bool) {
	registry := s.session
	// A failed initializer can be the first place a prior declaration
	// was boxed. Rebuild its methods from committed source on the next Eval.
	if len(dynamic) != 0 && registry.boxed == nil {
		registry.boxed = make(map[int]runtime.Type, len(dynamic))
	}
	for id, d := range dynamic {
		if d.ReflectInfo != nil && d.View != nil {
			registry.boxed[id] = d.View
		} else if _, seen := registry.boxed[id]; !seen {
			registry.boxed[id] = nil
		}
	}
	// Retain signatures of existing types even on failure. A new
	// declaration is reusable only if it joined the source history.
	for name, typ := range s.pending {
		if typ.fromInput && !commit {
			delete(registry.boxed, typ.id)
			continue
		}
		if registry.ids == nil {
			registry.ids = make(map[string]int)
		}
		registry.ids[name] = typ.id
	}
}

// Compiled type IDs may escape through writes to existing globals even
// when initialization fails. Only publish new declarations on success.
func (r *Repl) install(p *runtime.Program, s *replStep, decl string) error {
	r.types.last += len(s.types.pending)
	var i *runtime.Instance
	defer func() {
		// An observer can panic before ExtendSession returns. Only the
		// candidate descriptors are private and safe to roll back.
		s.types.publish(engine.CodeOf(p).ReplTypes, i != nil && decl != "")
		if i == nil {
			s.types.rollbackMethods()
		}
	}()
	i, err := engine.ExtendSession(r.instance, p, r.Budget)
	if err != nil {
		return err
	}
	r.instance, r.program = i, p
	r.imports, r.loaded = s.imports, s.loaded
	r.globals = s.globals
	r.declarations += decl
	return nil
}
