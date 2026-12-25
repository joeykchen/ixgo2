package compiler

import (
	"go/ast"
	"go/token"
	"go/types"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/methodset"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// All host adapters reserve results after evaluating their arguments.
func (b *emitter) hostCall(t *ast.CallExpr, h declaredHost) engine.Reg {
	pos := callPos(t)
	var plan engine.HostCall
	if h.Boxed != nil {
		plan.Boxed = b.boxedArgs(t, &h)
	} else {
		plan.X, plan.Y = b.directArgs(t, h.signature)
	}
	return b.boundCall(pos, b.nativeResults(pos, h.signature), plan, h)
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
	} else if n > 0 {
		args := b.callArgs(t.Args)
		operand := func(i int) engine.Reg {
			r := args[i].Index
			if types.IsInterface(sig.Params().At(i).Type()) {
				return b.boxArgument(t.Args, i, r)
			}
			return r
		}
		x = operand(0)
		if n == 2 {
			y = operand(1)
		}
	}
	return x, y
}

// Direct and variadic adapters write results in source order.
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
	for i, arg := range args {
		// Builtins print addresses without invoking methods.
		if sig == nil && (arg.Kind.IsAddress() || arg.Kind == engine.Callable) {
			src := b.boxArgument(t.Args, i, arg.Index)
			args[i] = b.printText(pos, src, engine.RenderAddress)
			continue
		}
		if arg.Kind.ScriptContainer() {
			b.fail(pos, "%s is script-only", arg.Kind)
		}
		switch arg.Kind {
		case engine.AnyKind, engine.ErrorKind, engine.InterfaceKind:
			// Only builtin printers have no signature. Lower interface words
			// before converting script records to printable host values.
			if sig == nil {
				args[i] = b.printText(pos, arg.Index, engine.RenderWords)
			}
		case engine.UntypedNil:
			// Go preserves an untyped nil in types.Info. Box it using the
			// receiving parameter type, leaving nil interfaces untouched.
			if sig != nil {
				param := sig.Params().At(min(i, fixed)).Type()
				if i >= fixed {
					param = param.(*types.Slice).Elem()
				}
				if !types.IsInterface(param) {
					args[i].Kind = b.kind(param, pos)
				}
			}
		case engine.Structure, engine.PointerKind:
			if !h.Records {
				b.fail(pos, "%s host arguments are unsupported", arg.Kind)
			}
			typ := b.argumentType(t.Args, i)
			args[i] = b.printArgument(pos, typ, arg)
		case engine.Callable:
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
	fixed := sig.Params().Len() - 1
	helper := "printArgs"
	if fixed != 0 {
		helper = "formatArgs"
	}
	id, ok := b.funcs[b.formatPackage.Scope().Lookup(helper)]
	if !ok {
		b.fail(pos, "missing fmt adapter %s", helper)
	}
	src := b.callWindow(t, sig.Params(), nil, !t.Ellipsis.IsValid())
	dst := b.reserve(pos, fixed+1)
	b.emit(pos, engine.OpCall, dst, id, src)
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
	if sel == nil {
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
	b.emit(pos, engine.OpCall, dst, b.methodTarget(sel, sel.Obj().(*types.Func), nil), recv)
	b.planned(pos, dst, &engine.PrintPlan{Op: engine.RenderString, Src: dst, Dst: dst})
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
