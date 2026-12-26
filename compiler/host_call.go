package compiler

import (
	"go/ast"
	"go/token"
	"go/types"

	"github.com/joeykchen/ixgo2/internal/engine"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/methodset"
	"github.com/joeykchen/ixgo2/internal/vm"
)

func (b *emitter) wrapNative(t *ast.CallExpr, mode engine.Opcode, builtin *types.Builtin, h *declaredHost) {
	pos := callPos(t)
	// Both go and defer evaluate arguments now, then enter a script
	// frame when the native function is ready to run.
	id := b.addFunction("<native>", pos)
	child := b.newEmitter(id)
	args := b.callArgs(t.Args)
	child.saved = make(map[ast.Expr]engine.Reg, len(t.Args))
	for i, e := range t.Args {
		child.saved[e] = engine.Reg(i)
	}
	child.reserve(pos, len(args))
	child.f.Params = make([]engine.Kind, len(args))
	start := b.reserve(pos, len(args))
	for i, arg := range args {
		child.f.Params[i] = arg.Kind
		b.move(pos, start+engine.Reg(i), arg.Index, arg.Kind)
	}
	if mode == engine.OpDefer && builtin != nil && builtin.Name() == "recover" {
		// A deferred builtin executes in the frame that registered it.
		// The synthetic native wrapper must not itself recover a panic.
		child.emit(pos, engine.OpRecover, child.alloc(pos), 1, 0)
	} else {
		child.nativeCall(t, builtin, h)
	}
	child.finish(pos)
	b.emit(pos, mode, 0, id, start)
}

func (b *emitter) nativeCall(t *ast.CallExpr, builtin *types.Builtin, h *declaredHost) engine.Reg {
	if h.control != 0 {
		return b.controlCall(t, h.signature, h.control)
	}
	if builtin != nil && h.Boxed == nil {
		name := builtin.Name()
		if name != "print" && name != "println" {
			return b.builtin(name, t)
		}
		// Default and redirected printers share the same argument plan.
		h.Origin.Name = name
		h.Boxed = engine.VoidAdapter(hostabi.BuiltinPrinter(nil, name == "println"))
	}
	pos := callPos(t)
	var plan engine.HostCall
	if h.Boxed != nil {
		plan.Boxed = b.boxedArgs(t, h)
	} else {
		plan.X, plan.Y = b.directArgs(t, h.signature)
	}
	return b.boundCall(pos, b.nativeResults(pos, h.signature), plan, *h)
}

func (b *emitter) controlCall(t *ast.CallExpr, sig *types.Signature, op engine.Opcode) engine.Reg {
	pos := callPos(t)
	if op == engine.OpExit {
		b.emit(pos, op, b.expr(t.Args[0]), 0, 0)
		return 0
	}
	result := b.nativeResults(pos, sig)
	x, y := b.callOperands(t.Args)
	if op == engine.OpAcquire {
		// A nil signal means we registered the release for this frame.
		// Waiters retry ordinary locks, but a Once completes on wakeup.
		b.hasDefer = true
		signal := b.alloc(pos)
		start := b.pc()
		b.emit(pos, engine.OpAcquire, signal, x, y)
		b.emit(pos, engine.OpNilRef, result, signal, 0)
		done := b.emit(pos, vm.True, 0, result, 0)
		b.emit(pos, engine.OpChanRecv, b.alloc(pos), signal, engine.Reg(engine.Boolean))
		b.emit(pos, vm.False, start, y, 0)
		b.patch(done)
		return result
	}
	b.emit(pos, op, result, x, y)
	return result
}

func (b *emitter) directArgs(t *ast.CallExpr, sig *types.Signature) (x, y engine.Reg) {
	// Up to two arguments fit directly in X and Y. Wider signatures use X
	// as the base of an ordinary script argument window. Results start at D.
	n := sig.Params().Len()
	if pack := sig.Variadic() && !t.Ellipsis.IsValid(); pack || n > 2 {
		x = b.callWindow(t, sig.Params(), nil, pack)
		if n == 2 {
			y = x + 1
		}
		return x, y
	}
	x, y = b.callOperands(t.Args)
	if n > 0 {
		x = b.directHostArg(t, sig, 0, x)
	}
	if n == 2 {
		y = b.directHostArg(t, sig, 1, y)
	}
	return x, y
}

func (b *emitter) directHostArg(t *ast.CallExpr, sig *types.Signature, i int, src engine.Reg) engine.Reg {
	if types.IsInterface(sig.Params().At(i).Type()) {
		return b.boxArgument(t.Args, i, src)
	}
	return src
}

// Direct and variadic adapters write results in source order.
func fixedHostArgs(sig *types.Signature, count int) int {
	if sig != nil && sig.Variadic() {
		return sig.Params().Len() - 1
	}
	return count
}

func hostParameter(sig *types.Signature, fixed, index int) types.Type {
	param := sig.Params().At(min(index, fixed)).Type()
	if index >= fixed {
		param = param.(*types.Slice).Elem()
	}
	return param
}

func (b *emitter) nativeResults(pos token.Pos, sig *types.Signature) engine.Reg {
	if sig == nil {
		return 0
	}
	results := sig.Results()
	if results.Len() == 1 {
		return b.temporary(pos, b.kind(results.At(0).Type(), pos))
	}
	return b.tupleBlock(pos, results, nil)
}

// Keep boxing out of the direct, statically typed host adapters.
func (b *emitter) boxedArgs(t *ast.CallExpr, h *declaredHost) *engine.BoxedCallPlan {
	sig := h.signature
	if h.Formatted && b.formatPackage != nil && b.needsFormat(t) {
		return b.formatArgs(t, sig)
	}
	pos := callPos(t)
	args := b.callArgs(t.Args)
	fixed := fixedHostArgs(sig, len(args))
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
	for i, arg := range args {
		switch {
		// Only builtin printers have no signature. Render addresses and
		// interface words without invoking user methods.
		case sig == nil && (arg.Kind.IsAddress() || arg.Kind == engine.Callable):
			src := b.boxArgument(t.Args, i, arg.Index)
			args[i] = b.printText(pos, src, engine.RenderAddress)
		case sig == nil && arg.Kind.IsInterface():
			args[i] = b.printText(pos, arg.Index, engine.RenderWords)
		case arg.Kind.ScriptContainer():
			b.fail(pos, "%s is script-only", arg.Kind)
		case arg.Kind == engine.UntypedNil && sig != nil:
			// Preserve nil interfaces and type nils passed to concrete parameters.
			param := hostParameter(sig, fixed, i)
			if !types.IsInterface(param) {
				args[i].Kind = b.kind(param, pos)
			}
		case arg.Kind == engine.Structure || arg.Kind == engine.PointerKind:
			if !h.Records {
				b.fail(pos, "%s host arguments are unsupported", arg.Kind)
			}
			args[i] = b.printArgument(pos, b.argumentType(t.Args, i), arg)
		case arg.Kind == engine.Callable:
			b.fail(pos, "passing script functions to a host procedure is unsupported")
		}
	}
	return &engine.BoxedCallPlan{Args: args, Fixed: fixed, Spread: spread, Tail: last, MaxArgs: h.MaxArgs}
}

// Avoid building a variadic slice for native scalars, including calls on
// a cold panic path inside an otherwise word-only function.
func (b *emitter) needsFormat(t *ast.CallExpr) bool {
	if t.Ellipsis.IsValid() {
		return true
	}
	for _, e := range t.Args {
		basic, ok := types.Unalias(b.info.TypeOf(e)).(*types.Basic)
		if !ok || basic.Kind() == types.UnsafePointer {
			return true
		}
	}
	return false
}

// Route the built-in formatters through one script helper. Its arguments
// have the original variadic layout, including tuple calls and spread tails.
func (b *emitter) formatArgs(t *ast.CallExpr, sig *types.Signature) *engine.BoxedCallPlan {
	pos := callPos(t)
	src := b.callWindow(t, sig.Params(), nil, !t.Ellipsis.IsValid())
	return b.formatWindow(pos, sig, src, true)
}

func (b *emitter) formatWindow(pos token.Pos, sig *types.Signature, src engine.Reg, render bool) *engine.BoxedCallPlan {
	fixed := fixedHostArgs(sig, 0)
	dst := src
	if render && b.formatPackage != nil {
		helper := "printArgs"
		if fixed != 0 {
			helper = "formatArgs"
		}
		id, ok := b.funcs[b.formatPackage.Scope().Lookup(helper)]
		if !ok {
			b.fail(pos, "missing fmt adapter %s", helper)
		}
		dst = b.reserve(pos, fixed+1)
		b.emit(pos, engine.OpCall, dst, id, src)
	}
	plan := &engine.BoxedCallPlan{Spread: true, Fixed: fixed, Tail: dst + engine.Reg(fixed)}
	if fixed != 0 {
		plan.Args = []engine.Variable{{Index: dst, Kind: engine.Text}}
	}
	return plan
}

func (b *emitter) printArgument(pos token.Pos, typ types.Type, arg engine.Variable) engine.Variable {
	methods := types.NewMethodSet(typ)
	sel, invalid := printSelection(methods)
	if methodset.Lookup(methods, "Format") != nil {
		b.fail(pos, "%s host arguments are unsupported", arg.Kind)
	}
	dst := b.alloc(pos)
	switch {
	case sel != nil:
		recv := arg.Index
		if arg.Kind == engine.Structure {
			recv = b.freeze(pos, recv, arg.Kind)
		}
		b.emit(pos, engine.OpCall, dst, b.methodTarget(sel, sel.Obj().(*types.Func), nil), recv)
		b.planned(pos, dst, &engine.PrintPlan{Op: engine.RenderString, Src: dst, Dst: dst})
	case arg.Kind == engine.Structure:
		b.printRecord(pos, typ.Underlying().(*types.Struct), dst, arg.Index, engine.RenderRecord)
	case invalid:
		b.fail(pos, "unsupported print method")
	default:
		b.printPointer(pos, typ.Underlying().(*types.Pointer), dst, arg.Index)
	}
	return engine.Variable{Index: dst, Kind: engine.AnyKind}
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

func (b *emitter) printRecord(pos token.Pos, st *types.Struct, dst, src engine.Reg, op engine.PrintOp) {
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
	b.planned(pos, dst, &engine.PrintPlan{Op: op, Src: src, Dst: dst, Fields: fields})
}

func (b *emitter) printText(pos token.Pos, src engine.Reg, op engine.PrintOp) engine.Variable {
	dst := b.alloc(pos)
	b.planned(pos, dst, &engine.PrintPlan{Op: op, Src: src, Dst: dst})
	return engine.Variable{Index: dst, Kind: engine.Text}
}

func (b *emitter) printPointer(pos token.Pos, ptr *types.Pointer, dst, src engine.Reg) {
	st, record := ptr.Elem().Underlying().(*types.Struct)
	if !record {
		if _, ok := ptr.Elem().Underlying().(*types.Basic); !ok {
			b.fail(pos, "unsupported print pointer %s", ptr)
		}
		b.planned(pos, dst, &engine.PrintPlan{Op: engine.RenderPointer, Src: src, Dst: dst})
		return
	}
	b.planned(pos, dst, &engine.PrintPlan{Op: engine.RenderNil, Dst: dst})
	test := b.alloc(pos)
	b.emit(pos, engine.OpNilRef, test, src, 0)
	skip := b.emit(pos, vm.True, 0, test, 0)
	b.printRecord(pos, st, dst, b.readRef(pos, src, 0), engine.RenderRecordPointer)
	b.patch(skip)
}
