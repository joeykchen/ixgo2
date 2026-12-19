package compiler

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"math"

	"github.com/joeykchen/ixgo2/internal/engine"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/vm"
)

var binaryOps = map[engine.Kind]map[token.Token]engine.Opcode{
	engine.Integer: {
		token.ADD: vm.IAdd, token.SUB: vm.ISub, token.MUL: vm.IMul, token.QUO: vm.IDiv, token.REM: vm.IRem,
		token.AND: vm.And, token.OR: vm.Or, token.XOR: vm.Xor, token.AND_NOT: vm.AndNot, token.SHL: vm.Shl, token.SHR: vm.Shr,
		token.EQL: vm.IEq, token.NEQ: vm.INe, token.LSS: vm.ILt, token.LEQ: vm.ILe, token.GTR: vm.IGt, token.GEQ: vm.IGe,
	},
	engine.Floating: {
		token.ADD: vm.FAdd, token.SUB: vm.FSub, token.MUL: vm.FMul, token.QUO: vm.FDiv,
		token.EQL: vm.FEq, token.NEQ: vm.FNe, token.LSS: vm.FLt, token.LEQ: vm.FLe, token.GTR: vm.FGt, token.GEQ: vm.FGe,
	},
	engine.Complex128Kind: {
		token.ADD: engine.OpCAdd, token.SUB: engine.OpCSub, token.MUL: engine.OpCMul, token.QUO: engine.OpCDiv,
		token.EQL: engine.OpCEq, token.NEQ: engine.OpCNe,
	},
	engine.Boolean: {token.EQL: vm.BEq, token.NEQ: vm.BNe},
	engine.Text:    {token.ADD: vm.Cat, token.EQL: vm.SEq, token.NEQ: vm.SNe, token.LSS: vm.SLt, token.LEQ: vm.SLe, token.GTR: vm.SGt, token.GEQ: vm.SGe},
}

// Non-scalar equality uses one operation per storage representation.
// Slices, functions and maps may only be compared with nil.
func equalityOp(k engine.Kind) engine.Opcode {
	switch {
	case k.IsArray():
		return engine.OpArrayEqual
	case k.IsChannel():
		return engine.OpChanEqual
	case k.IsAddress():
		return engine.OpPointerEqual
	case k == engine.ReflectValueKind || k.IsInterface():
		return engine.OpInterfaceEqual
	case k.IsSlice():
		return k.Sequence().NilTest
	case k == engine.Callable || k.IsMap():
		return engine.OpNilRef
	}
	return 0
}

func (b *emitter) binary(pos token.Pos, k engine.Kind, op token.Token, d, x, y engine.Reg) {
	if op == token.EQL || op == token.NEQ {
		if code := equalityOp(k); code != 0 {
			b.emit(pos, code, d, x, y)
			if op == token.NEQ {
				b.emit(pos, vm.Not, d, d, 0)
			}
			return
		}
	}
	code, ok := binaryOps[k.StorageKind()][op]
	if !ok {
		b.fail(pos, "unsupported %s operation %s", k, op)
	}
	if k.WideUnsigned() {
		code, x, y = engine.UnsignedOp(code, x, y)
	}
	b.emit(pos, code, d, x, y)
	if op.Precedence() != token.EQL.Precedence() {
		b.narrow(pos, k, d)
	}
}

func fitsImmediate(n int) bool { return int(int16(n)) == n }

// Memoized field updates need the source register to replay their effect.
func (b *emitter) canInlineOffset(delta int) bool {
	return b.p.MemoFields == nil && fitsImmediate(delta)
}

// Fold chained wrapping integer constant offsets such as (x - 100) - 1 or x + 1 - 1.
func (b *emitter) foldIntOffset(e *ast.BinaryExpr) (ast.Expr, int, bool) {
	var cur ast.Expr = e
	var delta int
	steps := 0
	for {
		cur = ast.Unparen(cur)
		bin, ok := cur.(*ast.BinaryExpr)
		if !ok || (bin.Op != token.ADD && bin.Op != token.SUB) || b.typeOf(bin) != engine.Integer {
			break
		}
		if _, saved := b.saved[bin]; saved {
			break
		}
		tv := b.info.Types[bin.Y]
		if tv.Value == nil || b.typeOf(bin.Y) != engine.Integer {
			break
		}
		v, exact := constant.Int64Val(tv.Value)
		if !exact || v < math.MinInt || v > math.MaxInt {
			break
		}
		if bin.Op == token.ADD {
			delta += int(v)
		} else {
			delta -= int(v)
		}
		steps++
		cur = bin.X
	}
	return cur, delta, steps > 1 || steps == 1 && (delta == 0 || b.canInlineOffset(delta))
}

func (b *emitter) emitIntOffset(pos token.Pos, d, x engine.Reg, delta int) {
	if b.canInlineOffset(delta) {
		b.emit(pos, vm.IAddImm, d, x, engine.Reg(delta))
		return
	}
	op := vm.IAdd
	if delta < 0 && delta != math.MinInt {
		op, delta = vm.ISub, -delta
	}
	b.emit(pos, op, d, x, b.literal(pos, vm.Integer(delta)))
}

// A tuple reserves its destination before evaluating any operand.
// Let arithmetic write there directly without borrowing another temporary.
// Allocate late on the normal path to reuse child expression registers.
func (b *emitter) emitExpr(e ast.Expr, dst *engine.Reg) engine.Reg {
	if r, ok := b.saved[e]; ok {
		return r
	}
	pos := e.Pos()
	result := func(k engine.Kind) engine.Reg {
		if dst != nil {
			return *dst
		}
		return b.temporary(pos, k)
	}
	if tv := b.info.Types[e]; tv.Value != nil {
		return b.constant(pos, tv.Value, b.typeOf(e))
	}
	if fn := b.specialize(e); fn != nil {
		if fn.Signature().Recv() != nil {
			return b.methodValue(e, fn)
		}
		return b.makeFunction(pos, b.funcs[fn], fn.Signature())
	}
	switch t := e.(type) {
	case *ast.ParenExpr:
		return b.expr(t.X)
	case *ast.FuncLit:
		return b.functionLiteral(t)
	case *ast.Ident:
		obj := b.info.ObjectOf(t)
		if h, ok := b.hosts[obj]; ok {
			return b.hostValue(pos, obj, h)
		}
		if id, ok := b.funcs[obj]; ok {
			return b.makeFunction(pos, id, obj.Type())
		}
		if _, ok := obj.(*types.Nil); ok {
			k := b.typeOf(t)
			if k.IsSlice() || k == engine.Callable || k.IsMap() || k == engine.UntypedNil || k.IsInterface() || k.IsChannel() || k.IsAddress() {
				return b.literal(pos, engine.Slot{})
			}
		}
		if _, ok := obj.(*types.Var); !ok {
			b.fail(pos, "unsupported value %q", t.Name)
		}
		if g, ok := b.globals[obj]; ok {
			return b.loadGlobal(t, g)
		}
		return b.readLocal(pos, obj)
	case *ast.StarExpr:
		return b.readRef(pos, b.expr(t.X), 0)
	case *ast.SelectorExpr:
		if obj := b.info.ObjectOf(t.Sel); obj != nil {
			if h, ok := b.hosts[obj]; ok {
				return b.hostValue(pos, obj, h)
			}
			if g, ok := b.globals[obj]; ok {
				return b.loadGlobal(t, g)
			}
			if id, ok := b.funcs[obj]; ok && b.info.Selections[t] == nil {
				return b.makeFunction(pos, id, obj.Type())
			}
		}
		if sel := b.info.Selections[t]; sel != nil && sel.Kind() != types.FieldVal {
			return b.methodValue(t, sel.Obj().(*types.Func))
		}
		// Records require a value copy before later arguments can mutate them.
		if dst != nil && b.typeOf(t) == engine.Structure {
			dst = nil
		}
		src, _ := b.selectPath(t.Pos(), b.root(t.X), b.fieldPath(t), false, dst)
		return src
	case *ast.UnaryExpr:
		if t.Op == token.ARROW {
			return b.receive(t)
		}
		if t.Op == token.AND {
			b.typeOf(t)
			return b.arrayPointer(pos, b.addressOf(t.X), b.typeOf(t.X))
		}
		x := b.expr(t.X)
		k := b.typeOf(t)
		var op engine.Opcode
		switch t.Op {
		case token.ADD:
			return x
		case token.NOT:
			op = vm.Not
		case token.XOR:
			op = vm.Inv
		case token.SUB:
			op = vm.INeg
			if k.IsComplex() {
				op = engine.OpCNeg
			} else if k.IsFloat() {
				op = vm.FNeg
			}
		default:
			b.fail(pos, "unsupported unary operator %s", t.Op)
		}
		d := result(k)
		b.emit(pos, op, d, x, 0)
		b.narrow(pos, k, d)
		return d
	case *ast.BinaryExpr:
		if (t.Op == token.ADD || t.Op == token.SUB) && b.typeOf(t) == engine.Integer {
			if base, delta, ok := b.foldIntOffset(t); ok {
				if delta == 0 {
					return b.emitExpr(base, dst)
				}
				x := b.expr(base)
				d := result(engine.Integer)
				b.emitIntOffset(t.OpPos, d, x, delta)
				return d
			}
		}
		x := b.expr(t.X)
		if t.Op == token.LAND || t.Op == token.LOR {
			d := result(engine.Boolean)
			b.move(pos, d, x, engine.Boolean)
			op := vm.False
			if t.Op == token.LOR {
				op = vm.True
			}
			skip := b.emit(t.OpPos, op, 0, x, 0)
			b.move(pos, d, b.expr(t.Y), engine.Boolean)
			b.patch(skip)
			return d
		}
		y := b.expr(t.Y)
		if t.Op == token.SHL || t.Op == token.SHR {
			y = b.shiftCount(t.OpPos, b.typeOf(t.Y), y)
		}
		d := result(b.typeOf(t))
		if t.Op == token.EQL || t.Op == token.NEQ {
			b.equal(t.OpPos, t.Op, d, t.X, t.Y, x, y)
		} else {
			b.binary(t.OpPos, b.typeOf(t.X), t.Op, d, x, y)
		}
		return d
	case *ast.TypeAssertExpr:
		return b.typeAssertion(t)
	case *ast.CallExpr:
		return b.call(t, engine.OpCall)
	case *ast.SliceExpr:
		return b.sliceExpr(t)
	case *ast.IndexExpr:
		pos := t.Lbrack
		k := b.typeOf(t.X)
		d := b.temporary(pos, b.typeOf(t))
		if k.IsMap() {
			b.readMap(t, d, engine.OpMapGet)
			return d
		}
		var src, index engine.Reg
		if k == engine.PointerKind || k.IsArray() && b.info.Types[t.X].Addressable() {
			addr, field := b.arrayAddress(t.X)
			index = b.expr(t.Index)
			src = b.arrayData(pos, addr, field, engine.OpArrayRead)
			if k == engine.PointerKind {
				k = b.arrayBehind(t.X)
			}
		} else {
			src, index = b.indexOperands(t, false)
		}
		if b.unsignedBound(t.Index) {
			b.checkUnsignedIndex(pos, k, src, index)
		}
		b.emit(pos, k.Sequence().Get, d, src, index)
		return d
	case *ast.CompositeLit:
		typ := b.info.TypeOf(t)
		// A nested literal may omit both the element type and its &.
		if ptr, ok := typ.Underlying().(*types.Pointer); ok {
			elem := ptr.Elem()
			value := b.compositeLiteral(t, elem)
			return b.arrayPointer(pos, b.newPointer(pos, value), b.kind(elem, pos))
		}
		return b.compositeLiteral(t, typ)
	}
	b.fail(pos, "unsupported expression %T", e)
	return 0
}

func (b *emitter) compositeLiteral(t *ast.CompositeLit, typ types.Type) engine.Reg {
	pos := t.Pos()
	k := b.kind(typ, pos)
	if k == engine.ReflectValueKind {
		return b.literal(pos, engine.Slot{})
	}
	if k == engine.Structure {
		return b.recordLiteral(t, typ)
	}
	if k.IsSlice() || k.IsArray() {
		return b.sequenceLiteral(t, k)
	}
	if !k.IsMap() {
		b.fail(pos, "unsupported composite literal")
	}
	d := b.alloc(pos)
	n := b.literal(pos, vm.Integer(len(t.Elts)))
	b.emit(pos, engine.OpMapMake, d, n, k.MapStorage())
	for _, item := range t.Elts {
		pair := item.(*ast.KeyValueExpr)
		key := b.keyOperand(pair.Pos(), typ, b.info.TypeOf(pair.Key), b.expr(pair.Key))
		value := b.expr(pair.Value)
		if k.Elem().IsInterface() {
			value = b.boxExpr(pair.Value, value)
		}
		b.writeMap(pair.Pos(), k, d, key, value)
	}
	return d
}

// Generated trees may only locate the call, without a position on its callee.
func callPos(t *ast.CallExpr) token.Pos {
	if pos := t.Pos(); pos.IsValid() {
		return pos
	}
	return t.Lparen
}

func (b *emitter) call(t *ast.CallExpr, mode engine.Opcode) engine.Reg {
	pos := callPos(t)
	if b.info.Types[t.Fun].IsType() {
		if len(t.Args) != 1 {
			b.fail(pos, "expected one conversion argument")
		}
		from, to := b.typeOf(t.Args[0]), b.typeOf(t)
		if from.IsSlice() && (to.IsArray() || to == engine.PointerKind) {
			return b.convertArray(t, to)
		}
		if to.IsInterface() {
			return b.boxExpr(t.Args[0], b.expr(t.Args[0]))
		}
		if from == engine.OpaqueKind || to == engine.OpaqueKind {
			return b.addressConversion(t, from, to)
		}
		return b.convert(pos, from, to, b.expr(t.Args[0]))
	}
	obj := b.callObject(t.Fun)
	builtin, isBuiltin := obj.(*types.Builtin)
	h, isHost := b.hosts[obj]
	if t.Ellipsis.IsValid() && isBuiltin && builtin.Name() != "append" {
		b.fail(pos, "spread arguments on this builtin are unsupported")
	}
	if mode != engine.OpCall && (isBuiltin || isHost) {
		b.wrapNative(t, mode, builtin)
		return 0
	}
	if isBuiltin {
		if isHost { // Redirected builtins keep their original type-checking rules.
			return b.boxedCall(t, h)
		}
		return b.builtin(builtin.Name(), t)
	}
	if isHost {
		return b.nativeCall(t, obj.Type().(*types.Signature), h)
	}
	return b.scriptCall(t, obj, mode)
}

func (b *emitter) arguments(pos token.Pos, args []ast.Expr, params *types.Tuple) engine.Reg {
	start := b.valueList(pos, args, params.Len(), params)
	if len(args) != 1 {
		return start
	}
	if params.Len() != 1 {
		return b.boxTuple(start, args, params)
	}
	src, k := b.argument(args[0], start, b.typeOf(args[0]), params.At(0).Type())
	if k == engine.Structure {
		return b.freeze(pos, src, k)
	}
	return src
}

// A fresh record has no other readers. Transfer it with a plain move or
// consume it in an in-place box. A shared record still needs one snapshot,
// taken by the box itself or by the caller when placing the argument.
func (b *emitter) argument(e ast.Expr, src engine.Reg, k engine.Kind, param types.Type) (engine.Reg, engine.Kind) {
	boxed := types.IsInterface(param)
	if k == engine.Structure && b.freshRecord(e, src) {
		if boxed {
			b.emit(e.Pos(), engine.OpInterfaceBox, src, src, b.interfaceType(e.Pos(), b.info.TypeOf(e)))
		}
		return src, engine.AnyKind
	}
	if boxed {
		return b.boxExpr(e, src), engine.AnyKind
	}
	return src, k
}

// Up to two arguments fit directly in X and Y. Wider signatures use X
// as the base of an ordinary script argument window. Results start at D.
func (b *emitter) nativeCall(t *ast.CallExpr, sig *types.Signature, h declaredHost) engine.Reg {
	pos := callPos(t)
	if h.control != 0 && (sig.Results().Len() != 0 || sig.Params().Len() > 1) {
		result := b.nativeResults(pos, sig)
		x := b.expr(t.Args[0])
		var y engine.Reg
		if len(t.Args) > 1 {
			y = b.expr(t.Args[1])
		}
		b.emit(pos, h.control, result, x, y)
		return result
	}
	if h.control != 0 {
		var arg engine.Reg
		if h.control == engine.OpExit {
			arg = b.expr(t.Args[0])
		}
		b.emit(pos, h.control, arg, 0, 0)
		return 0
	}
	if h.Boxed != nil {
		return b.boxedCall(t, h)
	}

	var plan engine.HostCall
	if n := sig.Params().Len(); sig.Variadic() && !t.Ellipsis.IsValid() {
		plan.X = b.tupleBlock(pos, sig.Params(), nil)
		b.callWindow(t, sig.Params(), plan.X, true)
		if n == 2 {
			plan.Y = plan.X + 1
		}
	} else if n > 2 {
		plan.X = b.arguments(pos, t.Args, sig.Params())
	} else if n > 0 {
		args := b.callArgs(t.Args)
		operand := func(i int) engine.Reg {
			r := args[i].Index
			if types.IsInterface(sig.Params().At(i).Type()) {
				return b.boxArgument(t.Args, i, r)
			}
			return r
		}
		plan.X = operand(0)
		if n == 2 {
			plan.Y = operand(1)
		}
	}
	return b.boundCall(pos, b.nativeResults(pos, sig), plan, h)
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

func (b *emitter) scriptCall(t *ast.CallExpr, obj types.Object, mode engine.Opcode) engine.Reg {
	pos := callPos(t)
	op, indirect := mode, engine.OpIndirect
	switch mode {
	case engine.OpDefer:
		indirect = engine.OpDeferIndirect
	case engine.OpGo:
		indirect = engine.OpGoIndirect
	}
	index, direct := b.scriptFunction(obj)
	var recv *types.Var
	if m, ok := obj.(*types.Func); ok {
		recv = m.Signature().Recv()
	}
	dynamic := recv != nil && types.IsInterface(recv.Type())
	useDirect := mode == engine.OpCall && len(b.direct) > 0
	if direct || dynamic {
		var target types.Type
		if sel := b.methodExpr(t.Fun); sel != nil {
			index = b.callMethodTarget(pos, sel, obj.(*types.Func), useDirect)
			recv, dynamic = nil, false
			if len(sel.Index()) == 1 {
				target = sel.Recv()
			}
		} else if recv != nil && !dynamic {
			target = recv.Type()
		}
		if useDirect && target != nil {
			if fn := b.directMethod(target, obj.(*types.Func)); fn != nil {
				op, index = engine.OpDirectCall, b.literal(pos, engine.Slot{X: fn})
			}
		}
	} else {
		if b.typeOf(t.Fun) != engine.Callable {
			b.fail(pos, "unsupported indirect call")
		}
		op = indirect
		index = b.expr(t.Fun)
	}
	sig := b.info.TypeOf(t.Fun).Underlying().(*types.Signature)
	var d, start engine.Reg
	if mode == engine.OpDefer {
		// The discarded results are written at drain time, when the
		// caller's own return tuple may already be live.
		d = b.sourceFunction().reserve(pos, sig.Results().Len())
	} else if mode == engine.OpCall {
		d = b.tupleBlock(pos, sig.Results(), nil)
	}
	pack := sig.Variadic() && !t.Ellipsis.IsValid()
	if recv != nil || pack {
		start = b.tupleBlock(pos, sig.Params(), recv)
		args := start
		if recv != nil {
			b.method(t.Fun, start)
			args++
		}
		b.callWindow(t, sig.Params(), args, pack)
	} else {
		start = b.arguments(pos, t.Args, sig.Params())
	}
	if dynamic {
		op = indirect
		index = b.resolveMethod(t.Lparen, obj.(*types.Func), start, useDirect)
		if useDirect {
			op = engine.OpDirectCall
		}
	}
	if direct {
		b.debugRead(pos, obj, 0, false)
	}
	b.emit(pos, op, d, index, start)
	return d
}

func (b *emitter) builtin(name string, t *ast.CallExpr) engine.Reg {
	pos := callPos(t)
	if name == "print" || name == "println" {
		h := engine.Host{Origin: engine.HostOrigin{Name: name}, Boxed: engine.VoidAdapter(hostabi.BuiltinPrinter(nil, name == "println"))}
		return b.boxedCall(t, declaredHost{Host: h})
	}
	var d engine.Reg
	switch name {
	case "Slice", "SliceData", "String", "StringData":
		return b.memoryView(name, t)
	case "Add":
		return b.shiftAddress(t.Args[0], t.Args[1], false)
	case "min", "max":
		return b.minmax(t, name == "min")
	case "new":
		b.typeOf(t)
		arg := t.Args[0]
		var src engine.Reg
		if b.info.Types[arg].IsType() {
			src = b.alloc(pos)
			b.zero(pos, src, b.info.TypeOf(arg))
		} else {
			src = b.snapshot(arg)
		}
		p := b.newPointer(pos, src)
		k := b.typeOf(arg)
		return b.prepareCell(pos, b.arrayPointer(pos, p, k), k)
	case "complex":
		args := b.callArgs(t.Args)
		d = b.alloc(pos)
		b.emit(pos, engine.OpComplex, d, args[0].Index, args[1].Index)
	case "real", "imag":
		op := engine.OpReal
		if name == "imag" {
			op = engine.OpImag
		}
		d = b.temporary(pos, b.typeOf(t))
		b.emit(pos, op, d, b.expr(t.Args[0]), 0)
	case "len", "cap":
		d = b.temporary(pos, engine.Integer)
		k := b.typeOf(t.Args[0])
		if k == engine.PointerKind {
			b.expr(t.Args[0])
			return b.literal(pos, vm.Integer(b.arrayBehind(t.Args[0]).ArrayLen()))
		}
		if k.IsChannel() {
			op := engine.OpChanLen
			if name == "cap" {
				op = engine.OpChanCap
			}
			b.emit(pos, op, d, b.expr(t.Args[0]), engine.Reg(k.ChannelElem()))
			return d
		}
		op := engine.OpMapLen
		if name == "cap" && !k.IsArray() {
			op = k.Sequence().Capacity
		} else if !k.IsMap() {
			op = k.Sequence().Length
		}
		b.emit(pos, op, d, b.expr(t.Args[0]), 0)
	case "recover":
		d = b.alloc(pos)
		b.emit(pos, engine.OpRecover, d, 0, 0)
	case "panic":
		arg := t.Args[0]
		typ := b.info.TypeOf(arg)
		k := b.kind(typ, arg.Pos())
		value := b.expr(arg)
		// Defined values must keep their dynamic type for recover.
		_, named := types.Unalias(typ).(*types.Named)
		if k.ScriptOnly() || k == engine.Callable || named && !types.IsInterface(typ) {
			value = b.box(pos, typ, value)
			k = engine.AnyKind
		}
		b.emitKind(t.Lparen, engine.OpPanic, value, k)
	case "close":
		b.emit(pos, engine.OpChanClose, 0, b.expr(t.Args[0]), engine.Reg(b.typeOf(t.Args[0]).ChannelElem()))
	case "delete":
		args := b.callArgs(t.Args)
		key := b.keyOperand(pos, b.argumentType(t.Args, 0), b.argumentType(t.Args, 1), args[1].Index)
		b.emit(pos, engine.OpMapDelete, args[0].Index, key, 0)
	case "make":
		d = b.alloc(pos)
		k := b.typeOf(t)
		if k.IsMap() || k.IsChannel() {
			n := b.literal(pos, engine.Slot{})
			if len(t.Args) > 1 {
				n = b.expr(t.Args[1])
			}
			if k.IsChannel() {
				b.emit(pos, engine.OpChanMake, d, n, engine.Reg(k.ChannelElem()))
			} else {
				b.emit(pos, engine.OpMapMake, d, n, k.MapStorage())
			}
			return d
		}
		n := b.expr(t.Args[1])
		capacity := n
		if len(t.Args) > 2 {
			capacity = b.expr(t.Args[2])
		}
		b.makeSequence(pos, b.info.TypeOf(t), k.Sequence(), d, n, capacity)
	case "append", "copy", "clear":
		return b.sequenceCall(name, t)
	default:
		b.fail(pos, "unsupported builtin %q", name)
	}
	return d
}

func (b *emitter) loadGlobal(e ast.Expr, g engine.Reg) engine.Reg {
	k := b.typeOf(e)
	dst := b.temporary(e.Pos(), k)
	b.emit(e.Pos(), b.globalOps(k).Load, dst, g, 0)
	return dst
}

// A qualified package variable is an ordinary global, not a struct field.
func (b *emitter) variableExpr(e ast.Expr) ast.Expr {
	e = ast.Unparen(e)
	if s, ok := e.(*ast.SelectorExpr); ok && b.info.Selections[s] == nil {
		obj := b.info.Uses[s.Sel]
		if _, ok := b.globals[obj]; ok || b.hosts[obj].address != nil {
			return s.Sel
		}
	}
	return e
}
