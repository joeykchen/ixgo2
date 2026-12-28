package compiler

import (
	"go/ast"
	"go/token"
	"go/types"
	"go/version"
	"slices"
	"strconv"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/gofront"
	"github.com/joeykchen/ixgo2/internal/typekey"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Analyze value declarations and ordinary bodies after declaring all globals.
// Generic bodies use the type information of each instantiation.
func (c *compiler) analyzeFiles(files []*ast.File) {
	for _, file := range files {
		v := c.info.FileVersions[file]
		shared := v != "" && version.Compare(v, "go1.22") < 0
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				obj := c.info.Defs[d.Name].(*types.Func)
				if t := c.templates[obj]; t != nil {
					t.SharedLoopVars = shared
					continue
				}
				if d.Body == nil {
					continue
				}
				if _, declared := c.funcs[obj]; declared {
					c.analyze(d.Body, shared)
					continue
				}
				if c.pending == nil {
					c.pending = make(map[*types.Func]sourceBody)
				}
				c.pending[obj] = sourceBody{c, d, shared}
			case *ast.GenDecl:
				if d.Tok == token.CONST || d.Tok == token.VAR {
					c.analyze(d, shared)
				}
			}
		}
	}
}

func (c *compiler) analyze(root ast.Node, shared bool) {
	var outer []types.Type
	if c.instance != nil {
		outer = c.instance.Args
	}
	locals := c.localTypes
	if locals == nil && c.step != nil && len(outer) > 0 {
		if c.step.types.locals == nil {
			c.step.types.locals = make(map[*types.TypeName]localType)
		}
		locals = c.step.types.locals
	}
	var ordinal int
	var fresh map[types.Object]bool
	var jump, hasClosure bool
	ast.PreorderStack(root, nil, func(node ast.Node, parents []ast.Node) bool {
		switch t := node.(type) {
		case *ast.TypeSpec:
			// Reflection numbers non-aliases in source order within a function,
			// including declarations in nested literals.
			if _, function := root.(*ast.BlockStmt); function && locals != nil && !t.Assign.IsValid() {
				ordinal++
				locals[c.info.Defs[t.Name].(*types.TypeName)] = localType{outer, ordinal}
			}
		case *ast.AssignStmt:
			c.viewAssignment(t)
			if t.Tok == token.DEFINE && len(t.Lhs) == 2 && len(t.Rhs) == 1 {
				c.pulls.declare(c.info, t.Lhs[0].(*ast.Ident), t.Lhs[1].(*ast.Ident), t.Rhs[0])
			}
		case *ast.ValueSpec:
			c.viewAssignment(t)
			if len(t.Names) == 2 && len(t.Values) == 1 {
				c.pulls.declare(c.info, t.Names[0], t.Names[1], t.Values[0])
			}
			if obj := c.zeroArrayCandidate(t, parents); obj != nil {
				if fresh == nil {
					fresh = make(map[types.Object]bool)
				}
				fresh[obj] = false
			}
		case *ast.Ident:
			if !hasClosure && len(fresh) == 0 && c.pulls == nil {
				break
			}
			v, ok := c.info.Uses[t].(*types.Var)
			if !ok || v.IsField() {
				break
			}
			if hasClosure && !c.captured[v] && outerVar(c.captureScope(t, parents), v) {
				c.captureLocal(v)
			}
			if c.pulls != nil {
				c.pulls.use(v, t, parents, c.captured[v])
			}
			if used, ok := fresh[v]; ok {
				if used || !c.prefixUse(t, parents) {
					delete(fresh, v)
				} else {
					fresh[v] = true
				}
			}
		case *ast.LabeledStmt:
			if _, loop := c.controlScope(parents); loop != nil {
				if c.labelScope == nil {
					c.labelScope = make(map[types.Object]*types.Scope)
				}
				c.labelScope[c.info.Defs[t.Label]] = c.info.Scopes[loop]
			}
		case *ast.DeferStmt:
			body, _ := c.controlScope(parents)
			c.noteBody(body, bodyDefers)
		case *ast.ReturnStmt:
			if !hasClosure || len(t.Results) == 0 {
				break
			}
			if body, loop := c.controlScope(parents); loop != nil {
				c.noteBody(body, bodyReturnsFromRange)
			}
		case *ast.BranchStmt:
			jump = jump || t.Tok == token.GOTO
		case *ast.UnaryExpr:
			if t.Op == token.AND {
				c.captureAddress(t.X)
				c.viewAssignment(t)
			}
		case *ast.IndexExpr:
			c.captureArray(t.X)
		case *ast.SliceExpr:
			c.captureArray(t.X)
		case *ast.SelectorExpr:
			sel := c.info.Selections[t]
			if sel != nil && sel.Kind() == types.MethodVal && isPointer(sel.Obj().Type().(*types.Signature).Recv().Type()) && !isPointer(c.info.TypeOf(t.X)) {
				c.captureAddress(t.X)
			}
		case *ast.FuncLit:
			hasClosure = true
		case *ast.ForStmt, *ast.RangeStmt:
			// Generated nodes may not have positions identifying their file.
			if shared {
				if c.sharedLoops == nil {
					c.sharedLoops = make(map[ast.Node]bool)
				}
				c.sharedLoops[t] = true
			}
			loop, ok := t.(*ast.RangeStmt)
			if !ok {
				break
			}
			c.viewAssignment(loop)
			hasClosure = hasClosure || c.isIterator(loop)
		}
		return true
	})
	if jump {
		return
	}
	for obj, used := range fresh {
		if !used {
			continue
		}
		if c.prefixArrays == nil {
			c.prefixArrays = make(map[types.Object]bool)
		}
		c.prefixArrays[obj] = true
	}
}

type bodyFlags uint8

const (
	bodyDefers bodyFlags = 1 << iota
	bodyReturnsFromRange
)

func (c *compiler) noteBody(body *ast.BlockStmt, flag bodyFlags) {
	if c.bodyFlags == nil {
		c.bodyFlags = make(map[*ast.BlockStmt]bodyFlags)
	}
	c.bodyFlags[body] |= flag
}

func (c *compiler) isIterator(loop *ast.RangeStmt) bool {
	_, ok := c.info.TypeOf(loop.X).Underlying().(*types.Signature)
	return ok
}

// Defers and results belong to the source function. Labels belong to
// the innermost yield closure within that function, even without positions.
func (c *compiler) controlScope(parents []ast.Node) (body *ast.BlockStmt, loop *ast.RangeStmt) {
	for _, parent := range slices.Backward(parents) {
		switch t := parent.(type) {
		case *ast.FuncLit:
			return
		case *ast.BlockStmt:
			body = t
		case *ast.RangeStmt:
			if loop == nil && c.isIterator(t) {
				loop = t
			}
		}
	}
	return
}

// A generated tree need not have monotonically increasing token positions.
// Scope ancestry distinguishes captured cells from locals even at token.NoPos.
func outerVar(scope *types.Scope, obj types.Object) bool {
	if scope == nil {
		return false
	}
	for s := scope.Parent(); s != nil; s = s.Parent() {
		if s == obj.Parent() {
			return true
		}
	}
	return false
}

// A range over a function closes over its assignment targets and body.
// The iterator expression itself belongs to the enclosing function.
func (c *compiler) captureScope(child ast.Node, parents []ast.Node) *types.Scope {
	for _, parent := range slices.Backward(parents) {
		switch t := parent.(type) {
		case *ast.FuncLit:
			if child == t.Body {
				return c.info.Scopes[t.Type]
			}
		case *ast.RangeStmt:
			if child != t.X && c.isIterator(t) {
				return c.info.Scopes[t]
			}
		}
		child = parent
	}
	return nil
}

// Closures, explicit addresses and iterator results require the same cells.
// Globals and host addresses already have stable storage.
func (c *compiler) captureLocal(v *types.Var) {
	if _, global := c.globals[v]; global || c.hosts[v].address != nil {
		return
	}
	if c.captured == nil {
		c.captured = make(map[types.Object]bool)
	}
	c.captured[v] = true
}

func (b *emitter) functionLiteral(lit *ast.FuncLit) engine.Reg {
	b.children++
	ordinal := strconv.Itoa(b.children)
	id := b.addFunction(b.f.Name+"$"+ordinal, lit.Pos())
	child := b.newEmitter(id)
	if b.qualifyNames {
		child.f.Qualified = b.f.Qualified + ".func" + ordinal
	}
	child.parent, child.scope = b, b.info.Scopes[lit.Type]
	sig := b.info.TypeOf(lit).Underlying().(*types.Signature)
	child.compileBody(lit.Pos(), sig, lit.Body)
	return b.makeFunction(lit.Pos(), id, sig)
}

func (b *emitter) makeFunction(pos token.Pos, id engine.Reg, typ types.Type) engine.Reg {
	fn := b.p.Funcs[id]
	fn.SignatureID = b.typeID(typ.Underlying())
	if len(fn.Captures) == 0 {
		return b.literal(pos, engine.Slot{X: &engine.Closure{Fn: fn}})
	}
	r := b.alloc(pos)
	b.emit(pos, engine.OpClosure, r, id, 0)
	return r
}

// Read an immutable captured pointer once per invocation. Only the
// pointer is stable: every field access still reads through it. Retain the
// cell for nested closures and the ordinary path for observable lifetimes.
func (b *emitter) preloadPointers(body *ast.BlockStmt) {
	if b.parent == nil || b.p.Finalizers || b.weakPointers {
		return
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch t := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.Ident:
			v := b.info.Uses[t]
			if _, done := b.preloaded[v]; done || !b.stablePointerParam(v) || !outerVar(b.scope, v) {
				break
			}
			if b.preloaded == nil {
				b.preloaded = make(map[types.Object]engine.Reg)
			}
			r := b.alloc(t.Pos())
			b.readCell(b.f.Entry, r, b.local(v))
			b.preloaded[v] = r
		}
		return true
	})
}

func (b *emitter) readLocal(pos token.Pos, obj types.Object) engine.Reg {
	if r, ok := b.preloaded[obj]; ok {
		return r
	}
	r := b.local(obj)
	if !b.captured[obj] {
		return r
	}
	d := b.scratch(pos)
	b.readCell(pos, d, r)
	return d
}

// Go 1.22 and later give each iteration its own copy of a declared
// loop variable, including the post statement.
func (b *emitter) nextIteration(init ast.Stmt) {
	if s, ok := init.(*ast.AssignStmt); ok && s.Tok == token.DEFINE {
		for _, e := range s.Lhs {
			obj := b.info.Defs[e.(*ast.Ident)]
			if b.captured[obj] {
				r := b.local(obj)
				b.boxCell(e.Pos(), r, b.snapshot(e))
			}
		}
	}
}

func (c *compiler) typeID(typ types.Type) int {
	if c.step != nil {
		return c.replType(typ).id
	}
	// Intern by types.Identical while assigning IDs in encounter order.
	// Most compiler sites revisit the exact type pointer. Keep that hot path
	// out of typeutil's structural hash while retaining identical-type fallback.
	if id, ok := c.typeCache[typ]; ok {
		return id
	}
	if id := c.typeIDs.At(typ); id != nil {
		return c.cacheTypeID(typ, id.(int))
	}
	id := c.typeIDs.Len() + 1
	c.typeIDs.Set(typ, id)
	return c.cacheTypeID(typ, id)
}

func (c *compiler) cacheTypeID(typ types.Type, id int) int {
	if c.typeCache == nil {
		c.typeCache = make(map[types.Type]int)
	}
	c.typeCache[typ] = id
	return id
}

// Mutation and slicing can retain a private backing store in the array's
// addressable cell. A later value read must snapshot that cell.
func (c *compiler) captureArray(e ast.Expr) {
	if _, ok := c.info.TypeOf(e).Underlying().(*types.Array); ok {
		c.captureAddress(e)
	}
}

func (b *emitter) selectorSelection(e ast.Expr) (*ast.SelectorExpr, *types.Selection) {
	s, ok := b.instanceBase(e).(*ast.SelectorExpr)
	if !ok {
		return nil, nil
	}
	return s, b.info.Selections[s]
}

func (b *emitter) methodExpr(e ast.Expr) *types.Selection {
	_, sel := b.selectorSelection(e)
	if sel == nil || sel.Kind() != types.MethodExpr {
		return nil
	}
	return sel
}

// Evaluate the receiver now. The wrapper reuses ordinary call frames so
// yielding, deferred calls and result tuples share the usual calling convention.
func (b *emitter) methodValue(e ast.Expr, m *types.Func) engine.Reg {
	s, sel := b.selectorSelection(e)
	pos := s.Pos()
	sig := b.info.TypeOf(e).Underlying().(*types.Signature)
	if sel.Kind() == types.MethodExpr {
		return b.makeFunction(pos, b.methodTarget(sel, m, nil), sig)
	}
	recv := m.Signature().Recv().Type()
	id, child := b.methodFrame(pos, m.Name(), sig, nil)
	if b.qualifyNames && m.Pkg() != nil {
		child.f.Qualified = traceName(m) + "-fm"
	}
	receiver := b.alloc(pos)
	b.method(s, receiver)
	if types.IsInterface(recv) {
		// Taking a method value on a nil interface panics immediately.
		b.checkReceiver(pos, receiver)
	}
	cell := b.alloc(pos)
	b.emit(pos, engine.OpBox, cell, receiver, 0)
	args := child.captureReceiver(pos, cell, b.kind(recv, pos))
	child.returnMethod(pos, m, args)
	return b.makeFunction(pos, id, sig)
}

func (b *emitter) captureReceiver(pos token.Pos, cell engine.Reg, recv engine.Kind) engine.Reg {
	captured := b.alloc(pos)
	b.f.Captures = []engine.Capture{{Src: cell, Dst: captured}}
	args := b.reserve(pos, len(b.f.Params)+1)
	b.readCell(pos, args, captured)
	if recv == engine.Structure {
		b.emit(pos, engine.OpCopyRecord, args, args, 0)
	}
	for i, k := range b.f.Params {
		b.move(pos, args+1+engine.Reg(i), engine.Reg(i), k)
	}
	return args
}

// Bound methods, method expressions and promoted methods share one ABI.
// Only the promoted receiver adapter adds an implicit parameter.
func (c *compiler) methodFrame(pos token.Pos, name string, sig *types.Signature, recv types.Type) (engine.Reg, *emitter) {
	id := c.addFunction(name, pos)
	b := c.newEmitter(id)
	if recv != nil {
		b.addParam(pos, recv)
	}
	b.wrapperSignature(pos, sig)
	return id, b
}

func (b *emitter) returnMethod(pos token.Pos, m *types.Func, args engine.Reg) {
	fn, ok := b.scriptFunction(m)
	op := engine.OpCall
	if !ok {
		if !types.IsInterface(m.Signature().Recv().Type()) {
			b.fail(pos, "unsupported method %s", m.Name())
		}
		fn = b.resolveMethod(pos, m, args, false)
		op = engine.OpIndirect
	}
	b.returnCall(pos, op, fn, args)
}

func (b *emitter) returnCall(pos token.Pos, op engine.Opcode, fn, args engine.Reg) {
	b.f.MethodWrap = true
	result := b.reserve(pos, len(b.f.Results))
	b.emit(pos, op, result, fn, args)
	b.finishWithResult(pos, result)
}

// Replace the first argument with the concrete receiver. The caller can
// now use the same indirect call or defer as it would for a function value.
func (b *emitter) resolveMethod(pos token.Pos, m *types.Func, receiver engine.Reg, direct bool) engine.Reg {
	key := b.interfaceMethod(m)
	site := engine.MethodSite{Direct: direct, Key: key, Native: b.nativeMethod(pos, key, m)}
	dst := b.alloc(pos)
	b.emit(pos, engine.OpResolveMethod, dst, receiver, b.literal(pos, engine.Slot{X: site}))
	return dst
}

// Native methods share the same frame shape and cache as script wrappers.
func (c *compiler) nativeMethod(pos token.Pos, key engine.MethodKey, m *types.Func) *engine.Closure {
	run := nativeQuery(m)
	if !run.Valid() {
		return nil
	}
	if c.nativeMethods == nil {
		c.nativeMethods = make(map[engine.MethodKey]*engine.Closure)
	} else if fn := c.nativeMethods[key]; fn != nil {
		return fn
	}
	id := c.queryFrame(pos, m, run)
	fn := &engine.Closure{Fn: c.p.Funcs[id]}
	c.nativeMethods[key] = fn
	return fn
}

// Only adapters with an explicit receiver are stateless. Bound method
// values capture a register from their enclosing function.
type adapterKey struct {
	recv   int
	method *types.Func
	direct *engine.BoundMethod
}

// Method expressions and interface tables take an explicit receiver.
// Delay promotion and dereferencing until invocation, including for defer.
// A promoted direct binding still needs to select the embedded receiver.
func (c *compiler) methodTarget(sel *types.Selection, m *types.Func, direct *engine.BoundMethod) engine.Reg {
	typ := sel.Recv()
	if types.Identical(typ, m.Signature().Recv().Type()) {
		if id, ok := c.scriptFunction(m); ok {
			return id
		}
	}
	key := adapterKey{c.typeID(typ), m, direct}
	if c.adapters == nil {
		c.adapters = make(map[adapterKey]engine.Reg)
	} else if id, ok := c.adapters[key]; ok {
		return id
	}
	// The caller retains its own position. A shared frame must not inherit
	// the first call site, which may even be in another package.
	pos := m.Pos()
	id, b := c.methodFrame(pos, "<"+m.Name()+">", m.Signature(), typ)
	c.adapters[key] = id
	if c.qualifyNames && m.Pkg() != nil {
		b.f.Qualified = methodName(typ, m.Name())
	}
	// Go's panicwrap applies only to *T forwarding directly to T.F.
	// Keep the check in the wrapper so defer registers the call before it panics.
	recv, ok := types.Unalias(m.Signature().Recv().Type()).(*types.Named)
	if ok && types.Identical(typ, types.NewPointer(recv)) {
		pkg, name := typekey.Path(recv.Obj().Pkg()), recv.Obj().Name()
		if recv.TypeArgs().Len() != 0 {
			name += "[...]"
		}
		msg := "value method " + pkg + "." + name + "." + m.Name() + " called using nil *" + name + " pointer"
		b.emit(pos, engine.OpCheckReceiver, 0, b.literal(pos, vm.Str(msg)), 0)
	}
	b.receiver(pos, sel, registerRoot(typ, 0), 0)
	if direct != nil {
		b.returnCall(pos, engine.OpDirectCall, b.literal(pos, engine.Slot{X: direct}), 0)
	} else {
		b.returnMethod(pos, m, 0)
	}
	return id
}

// Native methods share the script parameter window and write their results
// over its beginning. Reserve extra room for larger return tuples.
func (c *compiler) queryFrame(pos token.Pos, m *types.Func, run engine.NativeQuery) engine.Reg {
	var recv types.Type
	if v := m.Signature().Recv(); v != nil {
		recv = v.Type()
	}
	id, b := c.methodFrame(pos, engine.QueryFrameName(m.Name()), m.Signature(), recv)
	b.reserve(pos, max(0, len(b.f.Results)-len(b.f.Params)))
	b.emit(pos, engine.OpNativeQuery, b.literal(pos, engine.Slot{X: run}), 0, 0)
	if reflectAPI.selects[m.Signature()] {
		b.emit(pos, engine.OpSelect, 0, engine.DynamicSelectMode, 0)
	}
	b.wrapFunctionResults(pos, 0, m.Signature())
	b.finish(pos)
	return id
}

func (c *compiler) declareTemplate(d *ast.FuncDecl, fn *types.Func, file *types.Scope) bool {
	t := gofront.NewTemplate(d, fn, file, c.info)
	if t == nil {
		return false
	}
	if c.templates == nil {
		c.templates = make(map[types.Object]*gofront.Template)
	}
	c.templates[fn] = t
	return true
}

// Only type arguments can be stripped when resolving a name. An ordinary
// index still needs to evaluate the container and subscript at run time.
func (c *compiler) instanceBase(e ast.Expr) ast.Expr {
	switch t := ast.Unparen(e).(type) {
	case *ast.IndexExpr:
		if !c.info.Types[t.Index].IsType() {
			return nil
		}
		return ast.Unparen(t.X)
	case *ast.IndexListExpr:
		return ast.Unparen(t.X)
	default:
		return t
	}
}

// Calls and function values share the same go/types instance, including
// inferred type arguments and methods selected through a receiver.
func (c *compiler) namedObject(e ast.Expr) types.Object {
	var id *ast.Ident
	switch t := c.instanceBase(e).(type) {
	case *ast.Ident:
		id = t
	case *ast.SelectorExpr:
		if sel := c.info.Selections[t]; sel != nil && sel.Kind() == types.FieldVal {
			return nil
		}
		id = t.Sel
	default:
		return nil
	}
	obj := c.info.ObjectOf(id)
	if fn, ok := obj.(*types.Func); ok {
		template := c.templates[fn.Origin()]
		if inst, ok := c.info.Instances[id]; ok && template != nil {
			return c.instantiate(template, fn, inst)
		}
	}
	return obj
}

type sourceBody struct {
	unit   *compiler
	decl   *ast.FuncDecl
	shared bool
}

// Reserve an ID before scheduling the body so mutually recursive and
// cross-package references always resolve to the same function.
func (c *compiler) lookupFunction(obj types.Object) (engine.Reg, bool) {
	if id, ok := c.funcs[obj]; ok {
		return id, true
	}
	fn, _ := obj.(*types.Func)
	body, ok := c.pending[fn]
	if !ok {
		return 0, false
	}
	id := c.declaredFunction(fn, body.decl.Name.Pos())
	c.funcs[obj] = id
	c.ready = append(c.ready, body)
	return id, true
}

// Resolve a script call target, materializing imported method wrappers and
// generic instantiations only when a caller needs them.
func (c *compiler) scriptFunction(obj types.Object) (engine.Reg, bool) {
	id, ok := c.lookupFunction(obj)
	if ok {
		return id, true
	}
	fn, ok := obj.(*types.Func)
	if !ok {
		return 0, false
	}
	if method, ok := c.handleMethods[fn]; ok {
		return c.handleFrame(fn, method), true
	}
	if fn == reflectAPI.call || fn == reflectAPI.callSlice {
		id = c.reflectCallFrame(fn)
	} else if run, ok := queryMethods[fn]; ok {
		id = c.queryFrame(fn.Pos(), fn, run)
	} else {
		// Even methods without type parameters may need a concrete receiver.
		t := c.templates[fn.Origin()]
		if t == nil || t.Decl.Recv == nil || fn.Signature().TypeParams().Len() != 0 {
			return 0, false
		}
		concrete := c.instantiate(t, fn, types.Instance{Type: fn.Signature()})
		id = c.funcs[concrete]
	}
	c.funcs[fn] = id
	return id, true
}

func (c *compiler) reflectCallFrame(fn *types.Func) engine.Reg {
	pos := fn.Pos()
	id, b := c.methodFrame(pos, "reflect.Value."+fn.Name(), fn.Signature(), reflectAPI.value)
	var slice engine.Reg
	if fn == reflectAPI.callSlice {
		slice = 1
	}
	b.emit(pos, engine.OpReflectCall, slice, 0, 0)
	b.finish(pos)
	return id
}

func (c *compiler) instantiate(t *gofront.Template, fn *types.Func, inst types.Instance) *types.Func {
	s, fresh, err := t.Instantiate(fn, inst)
	if err != nil {
		c.fail(t.Decl.Pos(), "%v", err)
	}
	if fresh {
		// Reserve the ID before emitting the body so recursive calls find it.
		c.funcs[s.Func] = c.declaredFunction(t.Origin, t.Decl.Pos())
		c.instances = append(c.instances, s)
	}
	return s.Func
}

// Source bodies and generic instances can enqueue each other. Drain each
// queue in declaration-use order without recursive compilation.
func (c *compilation) compilePending() {
	for len(c.ready) > 0 || len(c.instances) > 0 {
		for j := 0; j < len(c.ready); j++ {
			b := c.ready[j]
			b.unit.analyze(b.decl.Body, b.shared)
			b.unit.compileFunc(b.decl)
		}
		c.ready = c.ready[:0]
		for j := 0; j < len(c.instances); j++ {
			c.compileInstance(c.instances[j])
		}
		c.instances = c.instances[:0]
	}
}

func (c *compilation) compileInstance(s *gofront.Instance) {
	info, sig, err := s.Check(c.p.Files)
	if err != nil {
		c.fail(s.Decl.Pos(), "%v", err)
	}
	unit := c.unit(s.Func.Pkg(), info)
	unit.instance = s
	unit.analyze(s.Decl.Body, s.SharedLoopVars)
	b := unit.newEmitter(c.funcs[s.Func])
	b.memoReceiver(s.Func.Signature().Recv())
	b.compileBody(s.Decl.Pos(), sig, s.Decl.Body)
}

// A call can supply the entire argument list. Evaluate it once, including
// a void REPL expression whose type is a nil *types.Tuple.
func (b *emitter) tupleArgs(exprs []ast.Expr) (*types.Tuple, engine.Reg, bool) {
	if len(exprs) == 1 {
		if tuple, ok := b.info.TypeOf(exprs[0]).(*types.Tuple); ok {
			return tuple, b.expr(exprs[0]), true
		}
	}
	return nil, 0, false
}

// At most two operands fit directly in instruction registers.
// A single multi-result argument already occupies both.
func (b *emitter) callOperands(args []ast.Expr) (x, y engine.Reg) {
	if _, start, ok := b.tupleArgs(args); ok {
		return start, start + 1
	}
	if len(args) > 0 {
		x = b.expr(args[0])
	}
	if len(args) > 1 {
		y = b.expr(args[1])
	}
	return x, y
}

func (b *emitter) callVariable(e ast.Expr) engine.Variable {
	return engine.Variable{Index: b.expr(e), Kind: b.typeOf(e)}
}

func (b *emitter) callArgs(exprs []ast.Expr) []engine.Variable {
	if tuple, start, ok := b.tupleArgs(exprs); ok {
		args := make([]engine.Variable, tuple.Len())
		for i := range args {
			args[i] = engine.Variable{Index: start + engine.Reg(i), Kind: b.kind(tuple.At(i).Type(), exprs[0].Pos())}
		}
		return args
	}
	args := make([]engine.Variable, len(exprs))
	for i, e := range exprs {
		args[i] = b.callVariable(e)
	}
	return args
}

func (b *emitter) drain(pos token.Pos) {
	if b.hasDefer {
		b.emit(pos, engine.OpDrain, 0, 0, 0)
	}
}

// Both defer and return belong to the surrounding source function,
// even when a loop body is lowered to nested iterator callbacks.
func (b *emitter) sourceFunction() *emitter {
	for b.f.RangeCell != 0 {
		b = b.parent
	}
	return b
}

func (b *emitter) rangeFunc(loop *ast.RangeStmt, iter *types.Signature, label string) {
	pos := loop.Pos()
	yield := iter.Params().At(0).Type().Underlying().(*types.Signature)
	id := b.addFunction("<range>", pos)
	child := b.newEmitter(id)
	child.parent, child.scope = b, b.info.Scopes[loop]
	var argTypes [2]types.Type
	for i := range yield.Params().Len() {
		arg := yield.Params().At(i)
		child.parameter(arg)
		argTypes[i] = arg.Type()
	}
	child.f.Results = []engine.Kind{engine.Boolean}
	child.results = yield.Results()
	// Every evaluation of the range expression gets a fresh state cell.
	state := b.alloc(pos)
	b.emit(pos, engine.OpRangeOpen, state, 0, 0)
	cell := child.alloc(pos)
	child.f.RangeCell = cell + 1
	child.f.Captures = append(child.f.Captures, engine.Capture{Src: state, Dst: cell})
	child.emit(pos, engine.OpRangeEnter, cell, 0, 0)
	child.rangeValues(loop, 0, 1, argTypes[0], argTypes[1])
	child.begin(true, label)
	child.loopBody(loop.Body)
	end := endPos(loop)
	child.yieldResult(end, true, 0)
	child.end()
	child.yieldResult(end, false, 0)
	child.finish(end)

	// The iterator and the yield function share normal VM call frames and
	// instruction accounting. Do not call back through an independent Func.
	arg := b.makeFunction(pos, id, yield)
	obj := b.namedObject(loop.X)
	if index, ok := b.scriptFunction(obj); ok {
		// For a method expression, yield is the explicit receiver.
		if recv := obj.Type().(*types.Signature).Recv(); recv != nil && b.methodExpr(loop.X) == nil {
			args := b.tupleBlock(pos, iter.Params(), recv)
			b.method(loop.X, args)
			b.move(pos, args+1, arg, engine.Callable)
			arg = args
		}
		b.emit(pos, engine.OpCall, 0, index, arg)
	} else {
		b.emit(pos, engine.OpIndirect, 0, b.expr(loop.X), arg)
	}
	b.emit(end, engine.OpRangeClose, state, 0, 0)
	// Run non-local branches only after the iterator has returned and
	// drained its own defers. An enclosing iterator may relay the exit.
	for i, br := range child.exits {
		id := b.literal(br.Pos(), vm.Integer(i+1))
		next := b.emit(br.Pos(), vm.JumpINe, 0, state, id)
		b.stmt(br)
		b.patch(next)
	}
}

func (b *emitter) rangeExit(exit ast.Stmt) {
	b.exits = append(b.exits, exit)
	b.yieldResult(exit.Pos(), false, engine.Reg(len(b.exits)))
}

func (b *emitter) yieldResult(pos token.Pos, more bool, exit engine.Reg) {
	result := b.literal(pos, vm.Boolean(more))
	b.emit(pos, engine.OpRangeLeave, b.f.RangeCell-1, result, exit)
	b.returnRegister(pos, result)
}

func (c *compiler) channelKind(ch *types.Chan, pos token.Pos) engine.Kind {
	elem := c.channelStorage(types.Unalias(ch.Elem()), pos)
	return engine.ChannelType(elem, engine.ChannelDirs[ch.Dir()])
}

// Only native channels may cross the host boundary. Keep records, pointers,
// closures and other scalars in private slots to preserve the exact element type.
func (c *compiler) channelStorage(t types.Type, pos token.Pos) engine.Kind {
	if k := scalarKind(t); k != engine.Void && t == t.Underlying() {
		return k
	}
	if types.Identical(t, types.Universe.Lookup("any").Type()) {
		return engine.AnyKind
	}
	return c.referenceKind(t, pos, engine.ReferenceKind)
}

// Evaluate the channel before its value. A select snapshots both operands
// before the next arm. Interface elements use ordinary assignment boxing.
func (b *emitter) channelElement(e ast.Expr) engine.Reg {
	return engine.Reg(b.typeOf(e).ChannelElem())
}

func (b *emitter) sendOperands(t *ast.SendStmt, eval func(ast.Expr) engine.Reg) (payload, channel, elem engine.Reg) {
	mark := b.temps.Mark()
	channelSrc := b.expr(t.Chan)
	channelKind := b.typeOf(t.Chan)
	channel = b.freeze(t.Chan.Pos(), channelSrc, channelKind)
	b.temps.Restore(mark)
	chanType := b.info.TypeOf(t.Chan).Underlying().(*types.Chan)
	elem = engine.Reg(channelKind.ChannelElem())
	// A queued or suspended send must own its value before the sender
	// or a later select operand can mutate the source record.
	if engine.Kind(elem) == engine.ReferenceKind && b.typeOf(t.Value) == engine.Structure {
		eval = b.snapshot
	}
	payload = eval(t.Value)
	if types.IsInterface(chanType.Elem()) {
		payload = b.boxExpr(t.Value, payload)
	}
	return
}

func (b *emitter) receive(e *ast.UnaryExpr) engine.Reg {
	op, n := engine.OpChanRecv, 1
	if _, ok := b.info.TypeOf(e).(*types.Tuple); ok {
		op, n = engine.OpChanRecvOK, 2
	}
	dst := b.reserve(e.Pos(), n)
	b.emit(e.Pos(), op, dst, b.expr(e.X), b.channelElement(e.X))
	b.ensureAggregate(e, dst)
	return dst
}

func (b *emitter) selectStmt(t *ast.SelectStmt, label string) {
	// Freeze operands in source order. Receiving destinations are evaluated
	// later, only for the chosen clause and after the communication.
	plan := new(engine.Selection)
	value := b.reserve(t.Pos(), 2)
	for _, node := range t.Body.List {
		comm := node.(*ast.CommClause).Comm
		if comm == nil {
			continue
		}
		var in engine.Instruction
		if send, ok := comm.(*ast.SendStmt); ok {
			in.Op = engine.OpChanSend
			in.D, in.A, in.B = b.sendOperands(send, b.snapshot)
		} else {
			var rhs ast.Expr
			if assign, ok := comm.(*ast.AssignStmt); ok {
				rhs = assign.Rhs[0]
			} else {
				rhs = comm.(*ast.ExprStmt).X
			}
			ch := ast.Unparen(rhs).(*ast.UnaryExpr).X
			in.Op = engine.OpChanRecvOK
			in.A = b.snapshot(ch)
			in.D = value
			in.B = b.channelElement(ch)
		}
		plan.Arms = append(plan.Arms, engine.SelectArm{Instruction: in})
	}
	b.emit(t.Pos(), engine.OpSelect, b.literal(t.Pos(), engine.Slot{X: plan}), 0, 0)
	b.begin(false, label)
	next := 0
	for _, node := range t.Body.List {
		clause := node.(*ast.CommClause)
		var received engine.Kind
		if clause.Comm == nil {
			plan.Fallback = b.pc()
		} else {
			arm := &plan.Arms[next]
			arm.PC = b.pc()
			if arm.Op == engine.OpChanRecvOK {
				received = engine.Kind(arm.B)
			}
			next++
		}
		if a, ok := clause.Comm.(*ast.AssignStmt); ok {
			// Feed the already received tuple through normal assignment,
			// including alias-safe LHS evaluation and interface boxing.
			b.ensureAggregate(a.Rhs[0], value)
			saved := b.saved
			b.saved = map[ast.Expr]engine.Reg{a.Rhs[0]: value}
			b.assign(a.Pos(), a.Lhs, a.Rhs)
			b.saved = saved
		}
		b.clearReceived(clause.Pos(), value, received)
		for _, stmt := range clause.Body {
			b.stmt(stmt)
		}
		b.flow.breaks = append(b.flow.breaks, b.jump(clause.Pos(), 0))
	}
	b.end()
}

// The receive pair is private to the select or loop. Do not let its
// copied payload keep an otherwise dead backing store alive in the body.
func (b *emitter) clearReceived(pos token.Pos, value engine.Reg, elem engine.Kind) {
	if elem == engine.ReferenceKind || elem == engine.AnyKind {
		b.zeroRegister(pos, value)
	}
}

func (b *emitter) rangeChannel(t *ast.RangeStmt, typ *types.Chan, label string) {
	pos := t.Pos()
	ch := b.snapshot(t.X)
	value := b.reserve(pos, 2)
	b.begin(true, label)
	start := b.pc()
	elem := b.channelElement(t.X)
	b.emit(pos, engine.OpChanRecvOK, value, ch, elem)
	b.flow.breaks = []int{b.branchFalse(pos, value+1)}
	b.rangeValues(t, value, 0, typ.Elem(), nil)
	b.clearReceived(pos, value, engine.Kind(elem))
	b.loopBody(t.Body)
	b.jump(pos, start)
	b.end()
}
