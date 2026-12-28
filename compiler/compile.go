// Package compiler translates Go source and typed host bindings into reusable
// runtime programs. The runtime package alone can load precompiled images.
package compiler

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"io/fs"
	"math"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/gofront"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/regalloc"
	"github.com/joeykchen/ixgo2/internal/typecheck"
	"github.com/joeykchen/ixgo2/internal/vm"
	"github.com/joeykchen/ixgo2/runtime"
	"golang.org/x/tools/go/types/typeutil"
)

// Compile accepts one Go source file. Type checking and symbol resolution
// complete before any initializer or host function is run.
func Compile(filename, source string, bindings runtime.Bindings) (*runtime.Program, error) {
	return compileFiles(Options{}, map[string]string{filename: source}, bindings)
}

// CompileFiles type checks and compiles one Go package in memory. The caller
// selects its files. Lexical filename order determines the order of init
// functions, while go/types orders variable initializers by dependency.
func CompileFiles(files map[string]string, bindings runtime.Bindings) (*runtime.Program, error) {
	return compileFiles(Options{}, files, bindings)
}

// CompileFilesWithEmbed captures strings, byte slices and embed.FS trees
// from assets rooted at the package directory. Source filenames are diagnostic
// labels only. A nil filesystem never falls back to disk.
func CompileFilesWithEmbed(files map[string]string, bindings runtime.Bindings, assets fs.FS) (*runtime.Program, error) {
	return compileFiles(Options{Assets: assets}, files, bindings)
}

// CompileFiles compiles the selected Go files with these options.
func (opt Options) CompileFiles(files map[string]string, bindings runtime.Bindings) (*runtime.Program, error) {
	return compileFiles(opt, files, bindings)
}

func compileFiles(opt Options, files map[string]string, bindings runtime.Bindings) (*runtime.Program, error) {
	if len(files) == 0 {
		return nil, fmt.Errorf("ixgo2: no Go files")
	}
	fs := token.NewFileSet()
	pkg, err := gofront.ParseFiles(fs, "", files)
	if err != nil {
		return nil, err
	}
	return opt.compileStep(fs, pkg, bindings, nil)
}

// One compilation owns the ID spaces, host bindings and pending
// specializations shared across all packages.
type compilation struct {
	step *replStep
	hostabi.BindingTypes
	bindingCache  map[*types.TypeName]*engine.NativeBinding
	inputs        dynamicInputs
	debugSymbols  map[types.Object]engine.DebugRef
	linkFuncs     map[string]*linkFunc
	memoize       bool
	methodBinds   map[string]map[string]runtime.DirectMethod
	handleMethods map[*types.Func]nativeTarget
	direct        map[directKey]*engine.BoundMethod
	p             *engine.Code
	hosts         map[types.Object]declaredHost
	globals       map[types.Object]engine.Reg
	funcs         map[types.Object]engine.Reg
	weakPointers  bool
	qualifyNames  bool
	formatPackage *types.Package
	references    map[types.Type]bool
	typeIDs       typeutil.Map
	typeCache     map[types.Type]int
	callbacks     []bool // signature keys emitted in this compilation, indexed by type ID
	dynamic       map[int]*engine.DynamicType
	nativeMethods map[engine.MethodKey]*engine.Closure
	adapters      map[adapterKey]engine.Reg
	localTypes    map[*types.TypeName]localType
	reflection    reflectionUses
	views         map[int]runtime.Type
	spareInfo     *types.Info
	templates     map[types.Object]*gofront.Template
	pending       map[*types.Func]sourceBody
	ready         []sourceBody
	instances     []*gofront.Instance
	recordShapes  map[types.Type]*engine.RecordShape
}

// A compiler analyzes one checked package or specialized body. Emitters
// built for the same unit share its type information and lexical analysis.
type compiler struct {
	*compilation
	info         *types.Info
	usedFuncs    map[*types.Func]bool
	captured     map[types.Object]bool
	pulls        localPulls
	bodyFlags    map[*ast.BlockStmt]bodyFlags
	sharedLoops  map[ast.Node]bool
	instance     *gofront.Instance
	labelScope   map[types.Object]*types.Scope
	viewOrigins  map[types.Object]ast.Expr
	keepInfo     bool
	memoryViews  bool
	scalarViews  bool
	prefixArrays map[types.Object]bool
}

func (s *compilation) unit(pkg *types.Package, info *types.Info) *compiler {
	c := &compiler{compilation: s, info: info}
	c.memoryViews, c.scalarViews = usesMemoryViews(pkg, info)
	return c
}

type emitter struct {
	*compiler
	f         *engine.Function
	locals    map[types.Object]engine.Reg
	preloaded map[types.Object]engine.Reg
	constants map[engine.Slot]engine.Reg
	children  int
	flow      *control
	labels    map[string]engine.Reg
	gotos     []pendingGoto
	exits     []ast.Stmt
	results   *types.Tuple
	parent    *emitter
	scope     *types.Scope
	saved     map[ast.Expr]engine.Reg
	hasDefer  bool
	temps     regalloc.Pool[blockShape]
	fixed     map[engine.Reg]bool
	ptrTemps  []engine.Reg
}

type compileError struct{ error }

func newHostSymbols() *engine.HostSymbols {
	return &engine.HostSymbols{
		Methods:      make(map[*engine.Function]string),
		Declarations: make(map[string]runtime.Symbol),
		Constants:    make(map[string]constant.Value),
		Types:        make(map[string]engine.ReceiverType),
		Aliases:      make(map[string]string),
	}
}

func newCode(fs *token.FileSet, target string, link engine.LoadOptions, expose bool) *engine.Code {
	p := &engine.Code{
		Target: target, Tracker: link.ExecutionTracker, Files: fs,
		Globals: make(map[string]engine.Variable),
		Names:   make(map[string]engine.Reg),
	}
	if expose {
		p.Symbols = newHostSymbols()
	}
	return p
}

func (c *compilation) fail(pos token.Pos, msg string, args ...any) {
	panic(compileError{fmt.Errorf("%s: %s", c.p.Files.Position(pos), fmt.Sprintf(msg, args...))})
}

// CompileAST compiles a single parsed Go file. See [CompileASTFiles].
func CompileAST(fs *token.FileSet, file *ast.File, bindings runtime.Bindings) (*runtime.Program, error) {
	return compileASTFiles(Options{}, fs, []*ast.File{file}, bindings)
}

// CompileAST applies the compilation options to a single parsed Go file.
func (opt Options) CompileAST(fs *token.FileSet, file *ast.File, bindings runtime.Bindings) (*runtime.Program, error) {
	return compileASTFiles(opt, fs, []*ast.File{file}, bindings)
}

// CompileASTFiles compiles a Go package in the supplied file order.
// All files must belong to fs. The program shares source positions, so
// keep the token files' line tables unchanged while the program is in use.
func CompileASTFiles(fs *token.FileSet, files []*ast.File, bindings runtime.Bindings) (*runtime.Program, error) {
	return compileASTFiles(Options{}, fs, files, bindings)
}

// CompileASTFiles applies the same options as [Options.CompileFiles].
func (opt Options) CompileASTFiles(fs *token.FileSet, files []*ast.File, bindings runtime.Bindings) (*runtime.Program, error) {
	return compileASTFiles(opt, fs, files, bindings)
}

func compileASTFiles(opt Options, fs *token.FileSet, files []*ast.File, bindings runtime.Bindings) (*runtime.Program, error) {
	if len(files) == 0 {
		return nil, fmt.Errorf("ixgo2: no Go files")
	}
	for _, file := range files {
		if fs == nil || file == nil || file.Name == nil || fs.File(file.Package) == nil {
			return nil, fmt.Errorf("ixgo2: expected a parsed Go file and its file set")
		}
	}
	// Keep generated positions and line directives, but add imports only
	// to this compilation. The frontend can reuse its file set.
	local := token.NewFileSet()
	for f := range fs.Iterate {
		local.AddExistingFiles(f)
	}
	return opt.compileStep(local, files, bindings, nil)
}

func (opt Options) compileStep(fs *token.FileSet, files []*ast.File, bindings runtime.Bindings, step *replStep) (program *runtime.Program, err error) {
	defer func() {
		switch r := recover().(type) {
		case nil:
		case compileError:
			program, err = nil, r.error
		default:
			panic(r)
		}
	}()
	opt.Target, err = opt.Target.Resolve()
	if err != nil {
		return nil, err
	}
	if opt.Memoize && !engine.MemoEnabled {
		return nil, engine.ErrMemoDisabled
	}
	link := opt.loadOptions()
	hosts, scopes, err := engine.ScopedBindings(link, bindings, nil)
	if err != nil {
		return nil, err
	}
	inputs := compileBindings{hosts: hosts, nativeName: opt.NativePackageName}
	declared := hostabi.BindingTypes{ScalarType: link.ScalarType, StructType: link.StructType}
	if err := inputs.splitSources(&declared); err != nil {
		return nil, err
	}

	// Host wrappers and reflection adapters have no source body to analyze.
	p := newCode(fs, opt.Target.GOOS+"/"+opt.Target.GOARCH, link, opt.ExposeMethods)
	c := compiler{compilation: &compilation{
		p: p, step: step, memoize: opt.Memoize,
		BindingTypes: declared,
		globals:      map[types.Object]engine.Reg{},
		funcs:        map[types.Object]engine.Reg{},
		hosts:        map[types.Object]declaredHost{},
	}}
	if c.ScalarType != nil || c.StructType != nil || len(c.Named) != 0 || len(c.BindingTypes.Values) != 0 {
		c.bindingCache = make(map[*types.TypeName]*engine.NativeBinding)
		p.Exports = engine.NewNativeExports()
	}
	if step != nil {
		p.GlobalCount = step.globalCount
	}
	pkg := types.NewPackage(scriptPath, files[0].Name.Name)
	root := unitBindings{overrides: inputs.overrides(files, ""), assets: opt.Assets, allowUnused: opt.AllowUnused, goVersion: opt.module.GoVersion}
	libs, err := c.registerLibraries(files, pkg, &inputs, opt)
	if err != nil {
		return nil, err
	}
	if err := c.compileUnit(libs, pkg, files, root); err != nil {
		return nil, err
	}
	if p.Symbols != nil || len(inputs.exposed) != 0 {
		c.collectSymbols(pkg, libs, inputs.exposed)
	}
	if step != nil {
		c.refreshREPLTypes(pkg)
	}
	if opt.Classes != nil {
		if err := c.linkClasses(pkg, opt.Classes.Clone()); err != nil {
			return nil, err
		}
	}
	c.compilePending()
	c.bindInputs(pkg, libs)
	c.reflectAdapters()
	if err := p.ValidateClasses(); err != nil {
		return nil, err
	}
	if step != nil {
		p.ReplTypes = c.dynamic
	}
	return engine.Link(p, scopes, c.memoize), nil
}

// Each package gets a fresh scope, but all share one call table and initializer list.
func (s *compilation) compileUnit(libs libraries, pkg *types.Package, files []*ast.File, bindings unitBindings) error {
	info := s.spareInfo
	s.spareInfo = nil
	if info == nil {
		info = typecheck.NewInfo()
		// File constraints may select older loop semantics even without a module.
		info.FileVersions = make(map[*ast.File]string, len(files))
	}
	var prepare func(*types.Checker) error
	if len(bindings.handles) != 0 {
		prepare = func(checker *types.Checker) error {
			return s.declareHandles(checker, pkg, bindings.handles)
		}
	}
	if err := typecheck.CheckWith(s.p.Files, files, pkg, libs, info, bindings.allowUnused, bindings.goVersion, prepare); err != nil {
		return err
	}
	// A REPL expression adds uses to the package before local analysis.
	if s.step != nil {
		if err := s.step.prepare(s.p.Files, pkg, info); err != nil {
			return err
		}
	}
	// Each importer, including source patches, can require tracing.
	if s.qualifyNames && !s.p.Tracing && slices.Contains(pkg.Imports(), libs["runtime"]) {
		s.p.Tracing = !runtimeConstantsOnly(pkg, info)
	}
	c := s.unit(pkg, info)
	if c.localTypes != nil {
		c.reflection.inspect(info, pkg.Path() == scriptPath)
	}
	if err := c.bindMethods(pkg); err != nil {
		return err
	}
	if bindings.builtin {
		if err := c.bindLibrary(pkg); err != nil {
			return err
		}
	}
	if err := c.linkNames(pkg, files); err != nil {
		return err
	}
	for d := range bindings.overrides {
		if _, ok := c.funcs[c.info.Defs[d.Name]]; ok {
			c.fail(d.Pos(), "cannot replace linked function %s", d.Name.Name)
		}
		if d.Type.TypeParams != nil {
			c.fail(d.Pos(), "cannot replace generic function %s", d.Name.Name)
		}
	}
	// Both modes can find an exported symbol without a use in the script.
	bindings.lazy = bindings.lazy && s.step == nil && s.p.Symbols == nil
	start := len(c.p.Init)
	var decls []*ast.FuncDecl
	for _, file := range files {
		// Directive diagnostics precede general representability checks.
		embedded := c.embed(file, bindings.assets, libs["embed"])
		decls = c.declare(file, decls, bindings, embedded)
	}
	c.analyzeFiles(files)
	c.compileGlobals(pkg, start)
	for _, d := range decls {
		if replacement, ok := bindings.overrides[d]; !ok {
			c.compileFunc(d)
		} else if err := c.compileOverride(d, replacement); err != nil {
			return err
		}
	}
	if !c.keepInfo && s.step == nil && pkg.Path() != scriptPath {
		s.spareInfo = typecheck.ReuseInfo(info)
	}
	return nil
}

// Only private, unreferenced declarations can be omitted. Methods may
// participate in implicit interface dispatch without a syntactic use.
func (c *compiler) unusedStub(d *ast.FuncDecl, obj *types.Func) bool {
	if d.Body != nil || d.Recv != nil || obj.Exported() || obj.Name() == "main" || obj.Name() == "init" {
		return false
	}
	// Build once per package, and only if a candidate actually exists.
	if c.usedFuncs == nil {
		c.usedFuncs = make(map[*types.Func]bool)
		for _, used := range c.info.Uses {
			if fn, ok := used.(*types.Func); ok && fn.Pkg() == obj.Pkg() {
				c.usedFuncs[fn] = true
			}
		}
	}
	return !c.usedFuncs[obj]
}

func (c *compiler) declare(file *ast.File, decls []*ast.FuncDecl, bindings unitBindings, embedded map[*ast.Ident]engine.EmbeddedFile) []*ast.FuncDecl {
	p, scope := c.p, c.info.Scopes[file]
	for _, d := range file.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			obj := c.info.Defs[d.Name].(*types.Func)
			id, linked := c.funcs[obj]
			_, overridden := bindings.overrides[d]
			switch {
			case linked:
				if d.Body != nil {
					c.fail(d.Pos(), "linked function %s has a body", obj.Name())
				}
			case bindings.allowUnused && !overridden && c.unusedStub(d, obj):
				continue
			case c.declareTemplate(d, obj, scope), bindings.lazy && d.Body != nil && obj.Name() != "init" && !overridden:
				// Deferred bodies retain their original type information.
				c.keepInfo = true
				continue
			default:
				id = c.declaredFunction(obj, d.Name.Pos())
				c.funcs[obj] = id
				decls = append(decls, d)
			}
			if d.Recv != nil || obj.Name() == "_" {
				continue
			}
			if obj.Name() == "init" {
				p.Init = append(p.Init, engine.Initializer{ID: id, Prior: c.step.priorInit(obj.Pkg(), d.Pos())})
			} else if obj.Pkg().Path() == scriptPath {
				p.Names[obj.Name()] = id
			}
		case *ast.GenDecl:
			if d.Tok != token.VAR {
				continue
			}
			for _, s := range d.Specs {
				for _, name := range s.(*ast.ValueSpec).Names {
					c.declareGlobal(name, embedded)
				}
			}
		}
	}
	return decls
}

func (c *compiler) declareGlobal(name *ast.Ident, embedded map[*ast.Ident]engine.EmbeddedFile) {
	obj := c.info.Defs[name]
	if _, host := c.hosts[obj]; host || name.Name == "_" {
		return
	}
	p := c.p
	k := c.kind(obj.Type(), name.Pos())
	index, linked := c.globals[obj]
	if !linked {
		index = engine.Reg(p.GlobalCount)
		if c.step != nil {
			index = c.step.bindGlobal(obj, p.GlobalCount)
		}
		if int(index) == p.GlobalCount {
			if p.GlobalCount >= math.MaxUint16 {
				c.fail(name.Pos(), "too many globals")
			}
			p.GlobalCount++
		}
		c.globals[obj] = index
		if k == engine.Structure || k.IsArray() {
			p.AddAggregate(index, k, c.aggregateShape(name.Pos(), obj.Type(), k))
		}
	}
	if data, ok := embedded[name]; ok {
		data.Target = engine.Variable{Index: index, Kind: k}
		p.Embedded = append(p.Embedded, data)
	}
	if obj.Pkg().Path() == scriptPath {
		c.publishGlobal(obj.Name(), obj, index, k)
	}
}

func (c *compiler) publishGlobal(name string, obj types.Object, index engine.Reg, k engine.Kind) {
	c.p.Globals[name] = engine.Variable{Index: index, Kind: k}
	if t := c.scalarBinding(obj.Type(), k); t != nil {
		c.p.Exports.Results[engine.ResultSite{Fn: nil, Index: int(index)}] = t
	}
}

func (c *compiler) compileGlobals(pkg *types.Package, start int) {
	// Imports are either entirely new or already initialized. Only the
	// REPL root can mix both kinds of initializer in dependency order.
	for order := c.info.InitOrder; len(order) > 0; start++ {
		pos := order[0].Rhs.Pos()
		prior := c.step.priorInit(pkg, pos)
		n := len(order)
		if c.step != nil && pkg.Path() == scriptPath {
			n = 1
			for n < len(order) && c.step.priorInit(pkg, order[n].Rhs.Pos()) == prior {
				n++
			}
		}
		id := c.addFunction("<globals>", pos)
		c.p.Init = slices.Insert(c.p.Init, start, engine.Initializer{ID: id, Prior: prior})
		c.emitGlobals(id, order[:n])
		order = order[n:]
	}
}

func (c *compiler) emitGlobals(id engine.Reg, order []*types.Initializer) {
	b := c.newEmitter(id)
	for _, init := range order {
		b.temps.Restore(regalloc.Mark{})
		rhs := []ast.Expr{init.Rhs}
		start := b.values(init.Rhs.Pos(), rhs, len(init.Lhs))
		for i, name := range init.Lhs {
			if name.Name() != "_" {
				k := c.kind(name.Type(), name.Pos())
				b.storeTarget(init.Rhs.Pos(), target{mode: targetGlobal, base: c.globals[name], k: k}, b.assigned(start, rhs, i, k))
			}
		}
	}
	b.f.BodyEnd = b.pc()
	b.finish(endPos(order[len(order)-1].Rhs))
}

func (c *compiler) missingBody(fn *types.Func) {
	c.fail(fn.Pos(), "%s.%s missing function body", fn.Pkg().Name(), fn.Name())
}

func (c *compiler) compileFunc(d *ast.FuncDecl) {
	obj := c.info.Defs[d.Name].(*types.Func)
	if d.Body == nil {
		if fn := c.declaredBinding(obj); fn != nil {
			c.bindDirect(d.Pos(), obj, fn)
			return
		}
		c.missingBody(obj)
	}
	b := c.newEmitter(c.funcs[obj])
	if c.step != nil && d == c.step.entry {
		c.step.fn = b.f
		if c.step.expr != nil {
			c.step.expression(b)
			return
		}
	}
	sig := obj.Signature()
	b.memoReceiver(sig.Recv())
	b.compileBody(d.Pos(), sig, d.Body)
}

func (b *emitter) parameter(param *types.Var) {
	pos := param.Pos()
	r := b.addParam(pos, param.Type())
	if param.Name() != "" && param.Name() != "_" {
		b.bindSignatureVar(pos, param, r)
	}
}

// Parameters, receivers and stored results belong to this frame. Their
// types were checked when adding the corresponding signature entries.
func (b *emitter) bindSignatureVar(pos token.Pos, v types.Object, r engine.Reg) {
	setRegister(&b.locals, v, r)
	if b.captured[v] {
		b.boxCell(pos, r, r)
	}
}

func (b *emitter) compileBody(pos token.Pos, sig *types.Signature, body *ast.BlockStmt) {
	b.f.Variadic = sig.Variadic()
	if recv := sig.Recv(); recv != nil {
		b.parameter(recv)
	}
	for param := range sig.Params().Variables() {
		b.parameter(param)
	}
	b.results = sig.Results()
	flags := b.bodyFlags[body]
	b.hasDefer = flags&bodyDefers != 0
	for result := range b.results.Variables() {
		if flags&bodyReturnsFromRange != 0 {
			b.captureLocal(result)
		}
		b.addResult(result.Pos(), result.Type())
		if result.Name() != "" || b.captured[result] {
			r := b.alloc(result.Pos())
			b.zero(pos, r, result.Type())
			b.bindSignatureVar(pos, result, r)
		}
	}
	b.preloadPointers(body)
	b.compileStatements(body)
	b.f.BodyEnd = b.pc()
	b.finish(endPos(body))
}

// Generated AST nodes can lack token positions. End may still return a
// token width added to NoPos, accidentally naming the first file in the set.
func endPos(node ast.Node) token.Pos {
	start := node.Pos()
	if !start.IsValid() {
		return token.NoPos
	}
	return max(start, node.End())
}

func (c *compiler) addFunction(name string, pos token.Pos) engine.Reg {
	if len(c.p.Funcs) >= engine.MaxFunctions {
		c.fail(pos, "too many functions")
	}
	id := engine.Reg(len(c.p.Funcs))
	c.p.Funcs = append(c.p.Funcs, &engine.Function{Name: name, ID: id, FunctionDebug: engine.FunctionDebug{Entry: pos, Qualified: name}})
	return id
}

func (c *compiler) newEmitter(id engine.Reg) *emitter {
	f := c.p.Funcs[id]
	if f.Code == nil {
		// Code and source positions grow in lockstep. Share the first
		// allocation while keeping each slice bounded by its own array.
		const initial = 8
		buf := new(struct {
			code      [initial]engine.Instruction
			locations [initial]token.Pos
		})
		f.Code, f.Locations = buf.code[:0], buf.locations[:0]
	}
	return &emitter{compiler: c, f: f}
}

func (b *emitter) finish(pos token.Pos) {
	b.finishWithResult(pos, 0)
}

// Wrappers without defers can return their result window directly at
// the recovery label. Ordinary bodies supply zero for the implicit return.
func (b *emitter) finishWithResult(pos token.Pos, result engine.Reg) {
	for _, jump := range b.gotos {
		pc, ok := b.labels[jump.label.Name]
		if !ok {
			b.fail(jump.label.Pos(), "unresolved goto %s", jump.label.Name)
		}
		b.f.Code[jump.pc].D = pc
	}
	b.f.Size = max(1, b.f.Size)
	// An interrupted function has no explicit return expression. After a
	// recovery it still drains older defers, then returns its current results.
	recovered := b.pc()
	b.drain(pos)
	if b.hasDefer && len(b.f.Results) != 0 {
		if b.hasResultSlots() {
			result = b.loadResults(pos)
		} else {
			result = b.reserve(pos, len(b.f.Results))
			for i := range b.f.Results {
				b.zero(pos, result+engine.Reg(i), b.results.At(i).Type())
			}
		}
	}
	b.returnRegister(pos, result)
	b.emit(pos, engine.OpUnwind, recovered, 0, 0)
	shareRecursiveRecords(b.f)
}

func (b *emitter) typeOf(e ast.Expr) engine.Kind { return b.kind(b.info.TypeOf(e), e.Pos()) }

func (b *emitter) alloc(pos token.Pos) engine.Reg {
	return b.reserve(pos, 1)
}

// Reserve before evaluating expressions so nested calls cannot split a
// parameter or result block. Multi-value returns use the same convention.
func (b *emitter) reserve(pos token.Pos, n int) engine.Reg {
	if n > math.MaxUint16-b.f.Size {
		b.fail(pos, "register limit exceeded")
	}
	start := engine.Reg(b.f.Size)
	b.f.Size += n
	return start
}

// A function with no source locals or literals needs neither lookup table.
func setRegister[K comparable](table *map[K]engine.Reg, key K, r engine.Reg) {
	if *table == nil {
		*table = make(map[K]engine.Reg)
	}
	(*table)[key] = r
}

func (b *emitter) local(obj types.Object) engine.Reg {
	if r, ok := b.locals[obj]; ok {
		return r
	}
	b.kind(obj.Type(), obj.Pos())
	r := b.alloc(obj.Pos())
	setRegister(&b.locals, obj, r)
	if b.fixed != nil {
		b.fixed[r] = true
	}
	// Unnamed result slots have no lexical scope. Synthetic iterator
	// bodies share these slots with the source function on explicit return.
	if b.f.RangeCell != 0 && obj.Parent() == nil || outerVar(b.scope, obj) {
		b.f.Captures = append(b.f.Captures, engine.Capture{Src: b.parent.local(obj), Dst: r})
	}
	return r
}

func (b *emitter) literal(pos token.Pos, s engine.Slot) engine.Reg {
	key := s
	if s.Kind() == vm.TextKind {
		// Text slots borrow their backing bytes. Intern equal constants by content.
		key = vm.Tagged(vm.TextKind, s.Text())
	}
	return b.keyedLiteral(pos, key, engine.Literal{Val: s})
}

func (b *emitter) keyedLiteral(pos token.Pos, key engine.Slot, lit engine.Literal) engine.Reg {
	if r, ok := b.constants[key]; ok {
		return r
	}
	r := b.alloc(pos)
	setRegister(&b.constants, key, r)
	lit.Index = r
	b.f.Literals = append(b.f.Literals, lit)
	return r
}

func (b *emitter) constant(pos token.Pos, v constant.Value, k engine.Kind) engine.Reg {
	return b.literal(pos, b.constantSlot(pos, v, k))
}

func (b *emitter) constantSlot(pos token.Pos, v constant.Value, k engine.Kind) engine.Slot {
	if k.IsInteger() {
		if k.WideUnsigned() {
			n, ok := constant.Uint64Val(constant.ToInt(v))
			if !ok || uint64(uint(n)) != n {
				b.fail(pos, "unsigned integer constant overflow")
			}
			return vm.Integer(int(n))
		}
		n, ok := constant.Int64Val(constant.ToInt(v))
		if !ok || int64(int(n)) != n {
			b.fail(pos, "integer constant overflow")
		}
		return vm.Integer(int(n))
	}
	switch k {
	case engine.Complex64Kind:
		re, _ := constant.Float32Val(constant.ToFloat(constant.Real(v)))
		im, _ := constant.Float32Val(constant.ToFloat(constant.Imag(v)))
		return vm.Complex(complex128(complex(re, im)))
	case engine.Complex128Kind:
		re, _ := constant.Float64Val(constant.ToFloat(constant.Real(v)))
		im, _ := constant.Float64Val(constant.ToFloat(constant.Imag(v)))
		return vm.Complex(complex(re, im))
	case engine.Float32Kind:
		n, _ := constant.Float32Val(constant.ToFloat(v))
		return vm.Number(float64(n))
	case engine.Floating:
		n, _ := constant.Float64Val(constant.ToFloat(v))
		return vm.Number(n)
	case engine.Boolean:
		return vm.Boolean(constant.BoolVal(v))
	case engine.Text:
		return vm.Str(constant.StringVal(v))
	}
	b.fail(pos, "unsupported constant %v", v)
	return engine.Slot{}
}

// Immediate kinds use both remaining operands, preserving the full array length.
func (b *emitter) emitKind(pos token.Pos, op engine.Opcode, dst engine.Reg, k engine.Kind) {
	b.emit(pos, op, dst, engine.Reg(k), engine.Reg(k>>16))
}

func (b *emitter) zeroRegister(pos token.Pos, dst engine.Reg) {
	b.emit(pos, vm.Zero, dst, 0, 0)
}

func (b *emitter) readCell(pos token.Pos, dst, src engine.Reg) {
	b.emit(pos, engine.OpReadCell, dst, src, 0)
}

func (b *emitter) returnRegister(pos token.Pos, src engine.Reg) {
	b.emit(pos, engine.OpReturn, src, 0, 0)
}

func (b *emitter) jump(pos token.Pos, target engine.Reg) int {
	return b.emit(pos, vm.Jump, target, 0, 0)
}

func (b *emitter) branchFalse(pos token.Pos, condition engine.Reg) int {
	return b.emit(pos, vm.False, 0, condition, 0)
}

func (b *emitter) emit(pos token.Pos, op engine.Opcode, a, x, y engine.Reg) int {
	pc := len(b.f.Code)
	if pc >= engine.MaxInstructions {
		b.fail(pos, "function exceeds bytecode limit")
	}
	b.f.Code = append(b.f.Code, engine.Instruction{Op: op, D: a, A: x, B: y})
	b.f.Locations = append(b.f.Locations, pos)
	return pc
}

func (b *emitter) pc() engine.Reg { return engine.Reg(len(b.f.Code)) }

func (b *emitter) patch(index int) { b.f.Code[index].D = b.pc() }

// Local copies and direct globals use the same storage representation.
// A record needs a value copy locally and an address-preserving global store.
func storageOps(k engine.Kind) (engine.Opcode, engine.GlobalOps) {
	switch k.StorageKind() {
	case engine.Integer:
		return vm.CopyInt, engine.GlobalOps{Load: vm.LoadInt, Store: vm.StoreInt}
	case engine.Floating:
		return vm.CopyFloat, engine.GlobalOps{Load: vm.LoadFloat, Store: vm.StoreFloat}
	case engine.Boolean:
		return vm.CopyBool, engine.GlobalOps{Load: vm.LoadBool, Store: vm.StoreBool}
	case engine.Structure:
		return engine.OpCopyRecord, engine.GlobalOps{Load: vm.Load, Store: engine.OpStoreStorage}
	}
	return vm.Move, engine.GlobalOps{Load: vm.Load, Store: vm.Store}
}

func (b *emitter) move(pos token.Pos, d, s engine.Reg, k engine.Kind) {
	if d != s {
		op, _ := storageOps(k)
		b.emit(pos, op, d, s, 0)
	}
}

func (b *emitter) planned(pos token.Pos, dst engine.Reg, plan engine.OperationPlan) engine.Reg {
	op := engine.MakeOperation(plan)
	b.emit(pos, engine.OpBuiltin, dst, engine.Reg(len(b.f.Operations)), 0)
	b.f.Operations = append(b.f.Operations, op)
	return dst
}

// A REPL can expose or hide symbols between evaluations while existing
// addresses stay live. Ordinary compilations still opt in explicitly.
func (b *emitter) globalOps(k engine.Kind) engine.GlobalOps {
	if k.IsArray() || (b.p.Symbols != nil || b.step != nil) && k.IndirectGlobal() {
		return engine.GlobalOps{Load: engine.OpLoadStorage, Store: engine.OpStoreStorage}
	}
	_, ops := storageOps(k)
	return ops
}

// Value receivers contribute their fields to the cache key. Pointer
// updates use a separate proof for the locations they access.
func (b *emitter) memoReceiver(recv *types.Var) {
	if recv == nil || !b.memoize || !b.p.CanMemoize() {
		return
	}
	st, ok := recv.Type().Underlying().(*types.Struct)
	if !ok || st.NumFields() > engine.MaxMemoArgs {
		return
	}
	fields := make([]engine.Kind, st.NumFields())
	for j := range fields {
		k := b.kind(st.Field(j).Type(), recv.Pos())
		if k.StorageKind() > engine.Boolean {
			return
		}
		fields[j] = k
	}
	b.p.SetMemoFields(b.f.ID, fields)
}

// A record may be shared between recursive activations only when the
// whole call graph neither modifies nor publishes it. Keep the same
// instruction count and parameter windows, including on Resume(1).
func shareRecursiveRecords(fn *engine.Function) {
	if len(fn.Params) == 0 || fn.Params[0] != engine.Structure || len(fn.Captures) != 0 {
		return
	}
	// Results must not expose a shared record to mutable caller code.
	for _, k := range fn.Results {
		if k.StorageKind() > engine.Boolean {
			return
		}
	}
	if fn.SelfCalls(true) == 0 {
		return
	}
	for pc, in := range fn.Code[:fn.BodyEnd] {
		if in.Op == engine.OpCopyRecord {
			fn.Code[pc].Op = vm.Move
		}
	}
}
