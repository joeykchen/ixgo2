package compiler

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"go/version"
	"slices"
	"strconv"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/gofront"
	"github.com/joeykchen/ixgo2/internal/methodset"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Find locals that need shared storage for an inner function.
// A variable's types.Object distinguishes shadows even if their names match.
func (c *compiler) findCaptures(files []*ast.File) {
	for _, file := range files {
		v := c.info.FileVersions[file]
		shared := v != "" && version.Compare(v, "go1.22") < 0
		for _, decl := range file.Decls {
			if d, ok := decl.(*ast.FuncDecl); ok {
				if template := c.templates[c.info.Defs[d.Name]]; template != nil {
					template.SharedLoopVars = shared
					continue
				}
			}
			c.scanCaptures(decl, shared)
		}
	}
}

func (c *compiler) scanCaptures(root ast.Node, shared bool) {
	var fresh map[types.Object]bool
	var jump bool
	ast.PreorderStack(root, nil, func(node ast.Node, parents []ast.Node) bool {
		// Generated loop nodes may have no token position. Record the
		// declaring file's semantics while visiting each statement.
		if shared {
			switch node.(type) {
			case *ast.ForStmt, *ast.RangeStmt:
				if c.sharedLoops == nil {
					c.sharedLoops = make(map[ast.Node]bool)
				}
				c.sharedLoops[node] = true
			}
		}
		switch node.(type) {
		case *ast.ValueSpec, *ast.AssignStmt, *ast.RangeStmt:
			c.viewAssignment(node)
		}
		switch t := node.(type) {
		case *ast.ValueSpec:
			if obj := c.zeroArrayCandidate(t, parents); obj != nil {
				if fresh == nil {
					fresh = make(map[types.Object]bool)
				}
				fresh[obj] = false
			}
		case *ast.Ident:
			if len(fresh) > 0 {
				obj := c.info.Uses[t]
				if used, ok := fresh[obj]; ok {
					if used || !c.prefixUse(t, parents) {
						delete(fresh, obj)
					} else {
						fresh[obj] = true
					}
				}
			}
		case *ast.LabeledStmt:
			// Record the innermost yield function owning each label while
			// the lexical parents are available. Generated nodes may lack positions.
			for _, parent := range slices.Backward(parents) {
				if _, ok := parent.(*ast.FuncLit); ok {
					break
				}
				loop, ok := parent.(*ast.RangeStmt)
				if !ok {
					continue
				}
				if _, ok := c.info.TypeOf(loop.X).Underlying().(*types.Signature); ok {
					if c.labelScope == nil {
						c.labelScope = make(map[types.Object]*types.Scope)
					}
					c.labelScope[c.info.Defs[t.Label]] = c.info.Scopes[loop]
					break
				}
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
			c.captureVars(c.info.Scopes[t.Type], t.Body)
		case *ast.RangeStmt:
			if _, ok := c.info.TypeOf(t.X).Underlying().(*types.Signature); ok {
				// The loop body and assignments to existing variables run
				// in the yield closure. The iterator expression does not.
				for _, node := range []ast.Node{t.Key, t.Value, t.Body} {
					if node != nil {
						c.captureVars(c.info.Scopes[t], node)
					}
				}
			}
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

func (c *compiler) captureVars(scope *types.Scope, node ast.Node) {
	for n := range ast.Preorder(node) {
		id, ok := n.(*ast.Ident)
		if !ok {
			continue
		}
		v, ok := c.info.Uses[id].(*types.Var)
		if !ok || v.IsField() || !outerVar(scope, v) {
			continue
		}
		c.captureLocal(v)
	}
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
	if b.p.Tracing {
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
			b.emit(b.f.Entry, engine.OpReadCell, r, b.local(v), 0)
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
	b.emit(pos, engine.OpReadCell, d, r, 0)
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
				b.emit(e.Pos(), engine.OpBox, r, b.snapshot(e), 0)
			}
		}
	}
}

func (c *compiler) typeID(typ types.Type) int {
	if c.step != nil {
		return c.replTypeID(typ)
	}
	// Intern by types.Identical while assigning IDs in encounter order.
	if id := c.typeIDs.At(typ); id != nil {
		return id.(int)
	}
	id := c.typeIDs.Len() + 1
	c.typeIDs.Set(typ, id)
	return id
}

// Mutation and slicing can retain a private backing store in the array's
// addressable cell. A later value read must snapshot that cell.
func (c *compiler) captureArray(e ast.Expr) {
	if _, ok := c.info.TypeOf(e).Underlying().(*types.Array); ok {
		c.captureAddress(e)
	}
}

func (b *emitter) methodExpr(e ast.Expr) *types.Selection {
	s, ok := instanceBase(e).(*ast.SelectorExpr)
	if !ok {
		return nil
	}
	sel := b.info.Selections[s]
	if sel == nil || sel.Kind() != types.MethodExpr {
		return nil
	}
	return sel
}

// Evaluate the receiver now. The wrapper reuses ordinary call frames so
// yielding, deferred calls and result tuples share the usual calling convention.
func (b *emitter) methodValue(e ast.Expr, m *types.Func) engine.Reg {
	s := instanceBase(e).(*ast.SelectorExpr)
	sel := b.info.Selections[s]
	pos := s.Pos()
	sig := b.info.TypeOf(e).Underlying().(*types.Signature)
	if sel.Kind() == types.MethodExpr {
		return b.makeFunction(pos, b.methodTarget(pos, sel, m), sig)
	}
	recv := m.Signature().Recv().Type()
	id, child := b.methodFrame(pos, m.Name(), sig, nil)
	if b.p.Tracing && m.Pkg() != nil {
		child.f.Qualified = traceName(m) + "-fm"
	}
	receiver := b.alloc(pos)
	b.method(s, receiver)
	if types.IsInterface(recv) {
		// Taking a method value on a nil interface panics immediately.
		b.emit(pos, engine.OpCheckReceiver, receiver, 0, 0)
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
	b.emit(pos, engine.OpReadCell, args, captured, 0)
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
	b.emit(pos, engine.OpReturn, result, 0, 0)
	b.finish(pos)
}

// Replace the first argument with the concrete receiver. The caller can
// now use the same indirect call or defer as it would for a function value.
func (b *emitter) resolveMethod(pos token.Pos, m *types.Func, receiver engine.Reg, direct bool) engine.Reg {
	key := b.methodKey(m)
	site := engine.MethodSite{Direct: direct, Key: key, Native: b.nativeMethod(pos, key, m)}
	dst := b.alloc(pos)
	b.emit(pos, engine.OpResolveMethod, dst, receiver, b.literal(pos, engine.Slot{X: site}))
	return dst
}

// Native methods share the same frame shape and cache as script wrappers.
func (c *compiler) nativeMethod(pos token.Pos, key engine.MethodKey, m *types.Func) *engine.Closure {
	if fn := c.nativeMethods[key]; fn != nil {
		return fn
	}
	run := nativeQuery(m)
	if !run.Valid() {
		return nil
	}
	id := c.queryFrame(pos, m, run)
	if c.nativeMethods == nil {
		c.nativeMethods = make(map[engine.MethodKey]*engine.Closure)
	}
	fn := &engine.Closure{Fn: c.p.Funcs[id]}
	c.nativeMethods[key] = fn
	return fn
}

// A promoted method expression takes the outer value even when its
// declaration is bound directly. Apply the selection inside the wrapper.
func (c *compiler) callMethodTarget(pos token.Pos, sel *types.Selection, m *types.Func, direct bool) engine.Reg {
	if direct && len(sel.Index()) > 1 {
		return c.methodAdapter(pos, sel, m, c.declaredBinding(m))
	}
	return c.methodTarget(pos, sel, m)
}

// Method expressions and interface tables both take an explicit receiver.
// Perform promotion or dereferencing inside the adapter so defer observes
// the receiver at invocation time, including any nil pointer panic.
func (c *compiler) methodTarget(pos token.Pos, sel *types.Selection, m *types.Func) engine.Reg {
	if id, ok := c.scriptFunction(m); ok && types.Identical(sel.Recv(), m.Signature().Recv().Type()) {
		return id
	}
	return c.methodAdapter(pos, sel, m, nil)
}

func (c *compiler) methodAdapter(pos token.Pos, sel *types.Selection, m *types.Func, direct *engine.BoundMethod) engine.Reg {
	typ := sel.Recv()
	id, b := c.methodFrame(pos, "<"+m.Name()+">", m.Signature(), typ)
	if c.p.Tracing && m.Pkg() != nil {
		b.f.Qualified = methodName(typ, m.Name())
	}
	// Go's panicwrap applies only to *T forwarding directly to T.F.
	// Keep the check in the wrapper so defer registers the call before it panics.
	recv, ok := types.Unalias(m.Signature().Recv().Type()).(*types.Named)
	if ok && types.Identical(typ, types.NewPointer(recv)) {
		pkg, name := packagePath(recv.Obj().Pkg()), recv.Obj().Name()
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

func instanceBase(e ast.Expr) ast.Expr {
	switch t := ast.Unparen(e).(type) {
	case *ast.IndexExpr:
		return ast.Unparen(t.X)
	case *ast.IndexListExpr:
		return ast.Unparen(t.X)
	default:
		return t
	}
}

// go/types records explicit and inferred type arguments at the same
// identifier, including the selected name of a method.
func (c *compiler) specialize(e ast.Expr) *types.Func {
	if len(c.templates) == 0 {
		return nil
	}
	var id *ast.Ident
	switch t := instanceBase(e).(type) {
	case *ast.Ident:
		id = t
	case *ast.SelectorExpr:
		id = t.Sel
	default:
		return nil
	}
	inst, ok := c.info.Instances[id]
	if !ok {
		return nil
	}
	fn, ok := c.info.Uses[id].(*types.Func)
	if !ok {
		return nil
	}
	t := c.templates[fn.Origin()]
	if t == nil {
		return nil
	}
	return c.instantiate(t, fn, inst)
}

// Resolve a script call target, materializing imported method wrappers and
// generic instantiations only when a caller needs them.
func (c *compiler) scriptFunction(obj types.Object) (engine.Reg, bool) {
	if id, ok := c.funcs[obj]; ok {
		return id, true
	}
	fn, ok := obj.(*types.Func)
	if !ok {
		return 0, false
	}
	if fn == reflectAPI.call || fn == reflectAPI.callSlice {
		pos := fn.Pos()
		id, b := c.methodFrame(pos, "reflect.Value."+fn.Name(), fn.Signature(), reflectAPI.value)
		var slice engine.Reg
		if fn == reflectAPI.callSlice {
			slice = 1
		}
		b.emit(pos, engine.OpReflectCall, slice, 0, 0)
		b.finish(pos)
		c.funcs[fn] = id
		return id, true
	}
	if run, ok := queryMethods[fn]; ok {
		id := c.queryFrame(fn.Pos(), fn, run)
		c.funcs[fn] = id
		return id, true
	}
	// Methods without their own type parameters still need a concrete
	// receiver when reached through a method set or interface dispatch.
	t := c.templates[fn.Origin()]
	if t == nil || t.Decl.Recv == nil || fn.Signature().TypeParams().Len() != 0 {
		return 0, false
	}
	concrete := c.instantiate(t, fn, types.Instance{Type: fn.Signature()})
	id := c.funcs[concrete]
	c.funcs[fn] = id
	return id, true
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

func (c *compilation) compileInstances() {
	base := token.Pos(c.p.Files.Base())
	// Compiling a body can enqueue more specializations.
	for i := 0; i < len(c.instances); i++ {
		s := c.instances[i]
		info, sig, err := s.Check(c.p.Files, base+token.Pos(i))
		if err != nil {
			c.fail(s.Decl.Pos(), "%v", err)
		}
		unit := c.unit(s.Func.Pkg(), info)
		unit.indexLocalTypes(s.Decl.Body, s.Args)
		unit.scanCaptures(s.Decl.Body, s.SharedLoopVars)
		b := unit.newEmitter(c.funcs[s.Func])
		b.memoReceiver(s.Func.Signature().Recv())
		b.compileBody(s.Decl.Pos(), sig, s.Decl.Body)
	}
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
		args[i] = engine.Variable{Index: b.expr(e), Kind: b.typeOf(e)}
	}
	return args
}

// Keep boxing out of the direct, statically typed host adapters.
func (b *emitter) boxedCall(t *ast.CallExpr, h declaredHost) engine.Reg {
	sig := h.signature
	pos := callPos(t)
	args := b.callArgs(t.Args)
	fixed := len(args)
	if sig != nil && sig.Variadic() {
		fixed = sig.Params().Len() - 1
	}
	spread := t.Ellipsis.IsValid()
	var last engine.Reg
	if spread {
		if b.kind(sig.Params().At(fixed).Type(), pos) != engine.AnySlice {
			b.fail(pos, "host spread requires ...any")
		}
		last = args[fixed].Index
		args = args[:fixed:fixed]
	}
	if h.MaxArgs > 0 && len(args) > h.MaxArgs {
		b.fail(pos, "host procedure accepts at most %d arguments", h.MaxArgs)
	}
	var verbs []byte
	if h.Formatted && !spread {
		verbs = b.formatArguments(t, args)
	}
	fn := b.callObject(t.Fun)
	plain := plainPrint(fn)
	wrapping := h.Formatted && b.formatPackage != nil && fn == b.formatPackage.Scope().Lookup("Errorf")
	if wrapping && spread {
		last = b.wrapArgument(pos, last, "errorValues")
	}
	for i, arg := range args {
		verb := byte(0)
		if verbs != nil {
			verb = verbs[i]
		}
		if wrapping && i >= fixed && (verb == 'w' || verbs == nil) && canWrapError(b.argumentType(t.Args, i)) {
			src := b.boxArgument(t.Args, i, arg.Index)
			args[i] = engine.Variable{Index: b.wrapArgument(pos, src, "errorValue"), Kind: engine.AnyKind}
			continue
		}
		printValue := plain || verb == 'v' || verb == '+'
		stringable := printValue || strings.IndexByte("sqxX", verb) >= 0
		if stringable && arg.Kind.IsScalar() {
			if typ, ok := types.Unalias(b.argumentType(t.Args, i)).(*types.Named); ok && typ.NumMethods() > 0 {
				args[i] = b.printArgument(pos, typ, arg)
			}
			continue
		}
		// Both builtins and %p print addresses without invoking methods.
		if sig == nil && (arg.Kind.IsAddress() || arg.Kind == engine.Callable) || verb == 'p' {
			src := b.boxArgument(t.Args, i, arg.Index)
			args[i] = b.printText(pos, src, engine.RenderAddress)
			continue
		}
		if arg.Kind.ScriptContainer() {
			// Only pass a validated native representation to fmt. Containers
			// whose elements have no host layout must stay inside the VM.
			typ := b.argumentType(t.Args, i)
			if !printValue || !b.printableContainer(pos, typ) {
				b.fail(pos, "%s is script-only", arg.Kind)
			}
			args[i] = b.printData(pos, b.box(pos, typ, arg.Index))
			continue
		}
		switch arg.Kind {
		case engine.AnyKind, engine.ErrorKind, engine.InterfaceKind:
			// Only builtin printers have no signature. Lower interface words
			// before converting script records to printable host values.
			if sig == nil {
				args[i] = b.printText(pos, arg.Index, engine.RenderWords)
			} else if stringable {
				args[i] = b.printDynamic(pos, arg.Index)
			} else if verb != 0 && verb != 'w' {
				// Numeric verbs need the underlying value without calling String.
				args[i] = b.printData(pos, arg.Index)
			}
		case engine.UntypedNil:
			// Go preserves an untyped nil in types.Info. Box it using the
			// receiving parameter type, leaving nil interfaces untouched.
			if sig != nil {
				last := sig.Params().Len() - 1
				param := sig.Params().At(min(i, last)).Type()
				if sig.Variadic() && i >= last {
					param = param.(*types.Slice).Elem()
				}
				if !types.IsInterface(param) {
					args[i].Kind = b.kind(param, pos)
				}
			}
		case engine.Structure, engine.PointerKind:
			if !h.Records && !printValue {
				b.fail(pos, "%s host arguments are unsupported", arg.Kind)
			}
			typ := b.argumentType(t.Args, i)
			view := printValue && needsRecordView(typ, verb == '+')
			args[i] = b.renderArgument(pos, typ, arg, view)
		case engine.Callable:
			if !printValue {
				b.fail(pos, "passing script functions to a host procedure is unsupported")
			}
			dst := b.alloc(pos)
			b.planned(pos, dst, &engine.PrintPlan{Op: engine.RenderPointer, Src: arg.Index, Dst: dst})
			args[i] = engine.Variable{Index: dst, Kind: engine.AnyKind}
		}
	}
	plan := &engine.BoxedCallPlan{Args: args, Fixed: fixed, Spread: spread, Tail: last, MaxArgs: h.MaxArgs}
	return b.boundCall(pos, b.nativeResults(pos, sig), engine.HostCall{Boxed: plan}, h)
}

// A non-error interface can still hold a concrete error at run time.
func canWrapError(t types.Type) bool {
	return types.IsInterface(t) || types.Implements(t, types.Universe.Lookup("error").Type().Underlying().(*types.Interface))
}

func (b *emitter) wrapArgument(pos token.Pos, src engine.Reg, name string) engine.Reg {
	id, ok := b.funcs[b.formatPackage.Scope().Lookup(name)]
	if !ok {
		b.fail(pos, "missing fmt adapter %s", name)
	}
	dst := b.alloc(pos)
	b.emit(pos, engine.OpCall, dst, id, src)
	return dst
}

func (b *emitter) printArgument(pos token.Pos, typ types.Type, arg engine.Variable) engine.Variable {
	return b.renderArgument(pos, typ, arg, false)
}

func (b *emitter) renderArgument(pos token.Pos, typ types.Type, arg engine.Variable, view bool) engine.Variable {
	methods := types.NewMethodSet(typ)
	sel, invalid := printSelection(methods)
	if sel == nil && arg.Kind.IsScalar() {
		return arg
	}
	if methodset.Lookup(methods, "Format") != nil {
		b.fail(pos, "%s host arguments are unsupported", arg.Kind)
	}
	if sel == nil {
		if view {
			return b.printData(pos, b.box(pos, typ, arg.Index))
		}
		if arg.Kind == engine.PointerKind {
			if invalid {
				b.fail(pos, "unsupported print method")
			}
			return b.printPointer(pos, typ.Underlying().(*types.Pointer), arg.Index)
		}
		return b.printRecord(pos, typ.Underlying().(*types.Struct), arg.Index, engine.RenderRecord)
	}
	recv := arg.Index
	if arg.Kind == engine.Structure {
		recv = b.freeze(pos, recv, arg.Kind)
	}
	dst := b.alloc(pos)
	b.emit(pos, engine.OpCall, dst, b.methodTarget(pos, sel, sel.Obj().(*types.Func)), recv)
	if arg.Kind == engine.Text {
		// Sprint uses the original string kind to decide where to add spaces.
		return engine.Variable{Index: dst, Kind: engine.Text}
	}
	b.planned(pos, dst, &engine.PrintPlan{Op: engine.RenderString, Src: dst, Dst: dst})
	return engine.Variable{Index: dst, Kind: engine.AnyKind}
}

func plainPrint(fn types.Object) bool {
	if fn == nil || fn.Pkg() == nil || fn.Pkg().Path() != "fmt" {
		return false
	}
	switch fn.Name() {
	case "Print", "Println", "Sprint", "Sprintln":
		return true
	}
	return false
}

func printSelection(methods *types.MethodSet) (selected *types.Selection, invalid bool) {
	for _, name := range []string{"Error", "String"} {
		if sel := methodset.Lookup(methods, name); sel != nil {
			sig := sel.Obj().(*types.Func).Signature()
			if sig.Params().Len() == 0 && sig.Results().Len() == 1 && types.Identical(sig.Results().At(0).Type(), types.Typ[types.String]) {
				return sel, false
			}
			invalid = true
		}
	}
	return nil, invalid
}

func (b *emitter) printRecord(pos token.Pos, st *types.Struct, src engine.Reg, op engine.PrintOp) engine.Variable {
	fields := make([]engine.Kind, st.NumFields())
	for i := range fields {
		typ := st.Field(i).Type()
		if _, ok := typ.Underlying().(*types.Pointer); ok {
			fields[i] = engine.PointerKind
			continue
		}
		if _, ok := typ.Underlying().(*types.Basic); !ok || methodset.Any(typ) {
			b.fail(pos, "unsupported print field of type %s", typ)
		}
		fields[i] = b.kind(typ, pos)
	}
	dst := b.alloc(pos)
	b.planned(pos, dst, &engine.PrintPlan{Op: op, Src: src, Dst: dst, Fields: fields})
	return engine.Variable{Index: dst, Kind: engine.AnyKind}
}

func (b *emitter) printText(pos token.Pos, src engine.Reg, op engine.PrintOp) engine.Variable {
	dst := b.alloc(pos)
	b.planned(pos, dst, &engine.PrintPlan{Op: op, Src: src, Dst: dst})
	return engine.Variable{Index: dst, Kind: engine.Text}
}

// Leave widths, indexing and malformed formats to fmt.
func simpleVerbs(format []byte, count int) []byte {
	verbs := make([]byte, count)
	n := 1
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			continue
		}
		i++
		if i == len(format) {
			return nil
		}
		if format[i] == '%' {
			continue
		}
		if n < count && format[i] == '+' && i+1 < len(format) && format[i+1] == 'v' {
			verbs[n] = '+'
			n++
			i++
			continue
		}
		if n >= count || !strings.ContainsRune("vTsdtxXqbfegwcp", rune(format[i])) {
			return nil
		}
		verbs[n] = format[i]
		if format[i] == 'T' || format[i] == 'p' {
			format[i] = 's'
		}
		n++
	}
	if n != count {
		return nil
	}
	return verbs
}

// Lower simple constant formats only for the built-in fmt adapters.
// Preserve argument evaluation, including calls whose type is known.
func (b *emitter) formatArguments(t *ast.CallExpr, args []engine.Variable) []byte {
	if len(t.Args) != len(args) {
		return nil
	}
	v := b.info.Types[t.Args[0]].Value
	if v == nil || v.Kind() != constant.String {
		return nil
	}
	original := constant.StringVal(v)
	format := []byte(original)
	verbs := simpleVerbs(format, len(args))
	for i, verb := range verbs {
		if verb == 'T' {
			args[i] = engine.Variable{Index: b.printType(t.Args[i], args[i]), Kind: engine.Text}
		}
	}
	if verbs != nil && string(format) != original {
		args[0] = engine.Variable{Index: b.literal(callPos(t), vm.Str(string(format))), Kind: engine.Text}
	}
	return verbs
}

func (b *emitter) printType(e ast.Expr, arg engine.Variable) engine.Reg {
	pos := e.Pos()
	typ := types.Unalias(types.Default(b.info.TypeOf(e)))
	if !types.IsInterface(typ) {
		name := runtimeTypeName(typ)
		if arg.Kind == engine.UntypedNil {
			name = "<nil>"
		} else if basic, ok := typ.(*types.Basic); ok {
			name = types.Typ[basic.Kind()].Name()
		}
		return b.literal(pos, vm.Str(name))
	}
	dst := b.alloc(pos)
	return b.planned(pos, dst, &engine.PrintPlan{Op: engine.RenderType, Src: arg.Index, Dst: dst})
}

func (b *emitter) printPointer(pos token.Pos, ptr *types.Pointer, src engine.Reg) engine.Variable {
	st, record := ptr.Elem().Underlying().(*types.Struct)
	if !record {
		if _, ok := ptr.Elem().Underlying().(*types.Basic); !ok {
			b.fail(pos, "unsupported print pointer %s", ptr)
		}
		dst := b.alloc(pos)
		b.planned(pos, dst, &engine.PrintPlan{Op: engine.RenderPointer, Src: src, Dst: dst})
		return engine.Variable{Index: dst, Kind: engine.AnyKind}
	}
	dst := b.alloc(pos)
	b.planned(pos, dst, &engine.PrintPlan{Op: engine.RenderNil, Dst: dst})
	test := b.alloc(pos)
	b.emit(pos, engine.OpNilRef, test, src, 0)
	skip := b.emit(pos, vm.True, 0, test, 0)
	v := b.printRecord(pos, st, b.readRef(pos, src, 0), engine.RenderRecordPointer)
	b.move(pos, dst, v.Index, engine.AnyKind)
	b.patch(skip)
	return engine.Variable{Index: dst, Kind: engine.AnyKind}
}

func (b *emitter) printableContainer(pos token.Pos, t types.Type) bool {
	switch t.Underlying().(type) {
	case *types.Map, *types.Array, *types.Slice:
		_, err := new(engine.DataView).Layout(b.descriptor(pos, types.Unalias(t)))
		return err == nil
	}
	return false
}

func needsRecordView(t types.Type, names bool) bool {
	if ptr, ok := t.Underlying().(*types.Pointer); ok {
		t = ptr.Elem()
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok || names {
		return ok
	}
	for f := range st.Fields() {
		switch f.Type().Underlying().(type) {
		case *types.Basic, *types.Pointer:
		default:
			return true
		}
	}
	return false
}

func (b *emitter) printData(pos token.Pos, src engine.Reg) engine.Variable {
	dst := b.alloc(pos)
	b.planned(pos, dst, &engine.PrintPlan{Op: engine.RenderData, Src: src, Dst: dst})
	return engine.Variable{Index: dst, Kind: engine.AnyKind}
}

// Dispatch Error before String as fmt does. Both methods stay on the VM
// stack so an instruction budget also covers the user-defined formatter.
func (b *emitter) printDynamic(pos token.Pos, src engine.Reg) engine.Variable {
	dst, recv := b.alloc(pos), b.reserve(pos, 2)
	var done []int
	for _, iface := range []types.Type{types.Universe.Lookup("error").Type(), standard["fmt"]["fmt.Stringer"].(libraryType).typ} {
		m := iface.Underlying().(*types.Interface).Method(0)
		b.emit(pos, engine.OpAssertOK, recv, src, b.interfaceType(pos, iface))
		next := b.emit(pos, vm.False, 0, recv+1, 0)
		fn := b.resolveMethod(pos, m, recv, false)
		b.emit(pos, engine.OpIndirect, dst, fn, recv)
		b.planned(pos, dst, &engine.PrintPlan{Op: engine.RenderString, Src: src, Dst: dst})
		done = append(done, b.emit(pos, vm.Jump, 0, 0, 0))
		b.patch(next)
	}
	b.planned(pos, dst, &engine.PrintPlan{Op: engine.RenderData, Src: src, Dst: dst})
	b.patchAll(done)
	return engine.Variable{Index: dst, Kind: engine.AnyKind}
}

// Decide before emitting any returns whether a result must survive
// draining defers or leaving a synthetic iterator body. Only an explicit
// return from such a body requires cells for otherwise unnamed results.
func (b *emitter) scanReturns(body *ast.BlockStmt) {
	isIterator := func(n ast.Node) bool {
		loop, ok := n.(*ast.RangeStmt)
		if !ok {
			return false
		}
		_, ok = b.info.TypeOf(loop.X).Underlying().(*types.Signature)
		return ok
	}
	needResults := b.results.Len() != 0
	ast.PreorderStack(body, nil, func(n ast.Node, parents []ast.Node) bool {
		switch t := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.DeferStmt:
			b.hasDefer = true
		case *ast.ReturnStmt:
			if needResults && len(t.Results) != 0 && slices.ContainsFunc(parents, isIterator) {
				for result := range b.results.Variables() {
					b.captureLocal(result)
				}
				needResults = false
			}
		}
		return needResults || !b.hasDefer
	})
}

func (b *emitter) wrapNative(t *ast.CallExpr, mode engine.Opcode, builtin *types.Builtin) {
	operands := t.Args
	pos := callPos(t)
	// Both go and defer evaluate arguments now, then enter a script
	// frame when the native function is ready to run.
	id := b.addFunction("<native>", pos)
	child := b.newEmitter(id)
	args := b.callArgs(operands)
	child.saved = make(map[ast.Expr]engine.Reg, len(operands))
	for i, e := range operands {
		child.saved[e] = engine.Reg(i)
	}
	child.reserve(pos, len(args))
	start := b.reserve(pos, len(args))
	for i, arg := range args {
		child.f.Params = append(child.f.Params, arg.Kind)
		b.move(pos, start+engine.Reg(i), arg.Index, arg.Kind)
	}
	if mode == engine.OpDefer && builtin != nil && builtin.Name() == "recover" {
		// A deferred builtin executes in the frame that registered it.
		// The synthetic native wrapper must not itself recover a panic.
		child.emit(pos, engine.OpRecover, child.alloc(pos), 1, 0)
	} else {
		child.call(t, engine.OpCall)
	}
	child.finish(pos)
	b.emit(pos, mode, 0, id, start)
}

func (b *emitter) callObject(fun ast.Expr) types.Object {
	if fn := b.specialize(fun); fn != nil {
		return fn
	}
	switch t := ast.Unparen(fun).(type) {
	case *ast.Ident:
		return b.info.ObjectOf(t)
	case *ast.SelectorExpr:
		return b.info.ObjectOf(t.Sel)
	}
	return nil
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
	child.stmt(loop.Body)
	child.patchAll(child.flow.continues)
	end := endPos(loop)
	child.yieldResult(end, true, 0)
	child.end()
	child.yieldResult(end, false, 0)
	child.finish(end)

	// The iterator and the yield function share normal VM call frames and
	// instruction accounting. Do not call back through an independent Func.
	arg := b.makeFunction(pos, id, yield)
	obj := b.callObject(loop.X)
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
	b.emit(pos, engine.OpReturn, result, 0, 0)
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
func (b *emitter) sendOperands(t *ast.SendStmt, eval func(ast.Expr) engine.Reg) (payload, channel, elem engine.Reg) {
	channel = b.snapshot(t.Chan)
	elem = engine.Reg(b.typeOf(t.Chan).ChannelElem())
	// A queued or suspended send must own its value before the sender
	// or a later select operand can mutate the source record.
	if engine.Kind(elem) == engine.ReferenceKind && b.typeOf(t.Value) == engine.Structure {
		eval = b.snapshot
	}
	payload = eval(t.Value)
	if types.IsInterface(b.info.TypeOf(t.Chan).Underlying().(*types.Chan).Elem()) {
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
	b.emit(e.Pos(), op, dst, b.expr(e.X), engine.Reg(b.typeOf(e.X).ChannelElem()))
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
			in.B = engine.Reg(b.typeOf(ch).ChannelElem())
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
		b.flow.breaks = append(b.flow.breaks, b.emit(clause.Pos(), vm.Jump, 0, 0, 0))
	}
	b.end()
}

// The receive pair is private to the select or loop. Do not let its
// copied payload keep an otherwise dead backing store alive in the body.
func (b *emitter) clearReceived(pos token.Pos, value engine.Reg, elem engine.Kind) {
	if elem == engine.ReferenceKind || elem == engine.AnyKind {
		b.emit(pos, vm.Zero, value, 0, 0)
	}
}

func (b *emitter) rangeChannel(t *ast.RangeStmt, typ *types.Chan, label string) {
	pos := t.Pos()
	ch := b.snapshot(t.X)
	value := b.reserve(pos, 2)
	b.begin(true, label)
	start := b.pc()
	b.emit(pos, engine.OpChanRecvOK, value, ch, engine.Reg(b.typeOf(t.X).ChannelElem()))
	b.flow.breaks = []int{b.emit(pos, vm.False, 0, value+1, 0)}
	b.rangeValues(t, value, 0, typ.Elem(), nil)
	b.clearReceived(pos, value, b.typeOf(t.X).ChannelElem())
	b.stmt(t.Body)
	b.patchAll(b.flow.continues)
	b.emit(pos, vm.Jump, start, 0, 0)
	b.end()
}
