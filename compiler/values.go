package compiler

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"math"
	"strconv"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/regalloc"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// The basic kinds shared by native maps and channels are a strict
// subset of the scalar kinds understood by the interpreter.
func scalarKind(t types.Type) engine.Kind {
	if b, ok := t.Underlying().(*types.Basic); ok {
		if k := basicKinds[b.Kind()]; k >= engine.Integer && k <= engine.Text {
			return k
		}
	}
	return engine.Void
}

var basicKinds = [...]engine.Kind{
	types.Bool: engine.Boolean, types.String: engine.Text, types.Int: engine.Integer,
	types.Int8: engine.Int8Kind, types.Int16: engine.Int16Kind, types.Int32: engine.RuneKind, types.Int64: engine.Int64Kind,
	types.Uint: engine.UintKind, types.Uint8: engine.ByteKind, types.Uint16: engine.Uint16Kind, types.Uint32: engine.Uint32Kind, types.Uint64: engine.Uint64Kind, types.Uintptr: engine.UintptrKind,
	types.Float32: engine.Float32Kind, types.Float64: engine.Floating,
	types.Complex64: engine.Complex64Kind, types.Complex128: engine.Complex128Kind,
	types.UnsafePointer: engine.OpaqueKind, types.UntypedNil: engine.UntypedNil,
}

func (c *compiler) kind(t types.Type, pos token.Pos) engine.Kind {
	if t != nil {
		switch u := types.Default(t).Underlying().(type) {
		case *types.Basic:
			if k := basicKinds[u.Kind()]; k != engine.Void {
				if strconv.IntSize < 64 && (k == engine.Int64Kind || k == engine.Uint64Kind) {
					c.fail(pos, "unsupported %v on 32-bit host", t)
				}
				return k
			}
		case *types.Pointer:
			return c.referenceKind(u.Elem(), pos, engine.PointerKind)
		case *types.Interface:
			if u.Empty() {
				return engine.AnyKind
			}
			if types.Identical(t, types.Universe.Lookup("error").Type()) {
				return engine.ErrorKind
			}
			if u.IsMethodSet() {
				return engine.InterfaceKind
			}
		case *types.Array:
			if u.Len() > engine.ArrayLimit(types.Identical(u.Elem(), types.Typ[types.Byte])) {
				c.fail(pos, "array length exceeds element limit")
			}
			if k := c.arrayElement(u.Elem(), pos); k != engine.Void {
				if k.ShapedElement() && u.Len() > int64(c.elementShape(pos, u).MaxElements()) {
					c.fail(pos, "record array exceeds slot limit")
				}
				return engine.ArrayOf(k, u.Len())
			}
		case *types.Chan:
			if k := c.channelKind(u, pos); k != engine.Void {
				return k
			}
		case *types.Map:
			if k := c.mapKind(u, pos); k != engine.Void {
				return k
			}
		case *types.Signature:
			if u.Variadic() {
				// An indirect call needs the same supported final slice
				// type as a declaration, even if the function is nil.
				c.kind(u.Params().At(u.Params().Len()-1).Type(), pos)
			}
			return engine.Callable
		case *types.Struct:
			if u == reflectAPI.value.Underlying() {
				return engine.ReflectValueKind
			}
			c.recordShape(u, pos)
			return engine.Structure
		case *types.Slice:
			if k := c.sliceKind(u.Elem(), pos); k != engine.Void {
				return k
			}
		}
	}
	c.fail(pos, "unsupported type %v", t)
	return engine.Void
}

// Slices use the array element table, including pointer cells, named
// records and empty structs. A recursive slice edge needs a finite check.
func (c *compiler) sliceKind(elem types.Type, pos token.Pos) engine.Kind {
	switch u := elem.Underlying().(type) {
	case *types.Struct:
		if u == reflectAPI.value.Underlying() {
			return engine.ReferenceSlice
		}
	case *types.Signature:
		// A variadic function may take a slice of its own type.
		return engine.FunctionSlice
	case *types.Array:
		return c.referenceKind(elem, pos, engine.ArraySlice)
	}
	if a := c.arrayElement(elem, pos).ArrayOps(); a != nil {
		return a.Slice
	}
	return engine.Void
}

// Reference edges can return to the same map or record. Visit each
// target once without retaining go/types objects in the finished program.
func (c *compiler) referenceKind(t types.Type, pos token.Pos, k engine.Kind) engine.Kind {
	if c.references[t] {
		return k
	}
	if c.references == nil {
		c.references = make(map[types.Type]bool)
	}
	c.references[t] = true
	c.kind(t, pos)
	return k
}

func (b *emitter) narrow(pos token.Pos, k engine.Kind, d engine.Reg) {
	if k == engine.Complex64Kind {
		b.emit(pos, engine.OpComplex64, d, d, 0)
	} else if k == engine.Float32Kind {
		b.emit(pos, engine.OpFloat32, d, d, engine.Reg(engine.Floating))
	} else if k.Narrow() {
		b.emit(pos, engine.OpNarrow, d, d, engine.Reg(k))
	}
}

func (b *emitter) binaryRHS(pos token.Pos, op token.Token, rhs ast.Expr) engine.Reg {
	if op != token.SHL && op != token.SHR {
		return b.expr(rhs)
	}
	// go/types accepts integer-valued untyped floats and complex constants as
	// shift counts. Read the exact integer, without defaulting its type.
	if v := b.info.Types[rhs].Value; v != nil {
		n, ok := constant.Uint64Val(constant.ToInt(v))
		if !ok {
			b.fail(rhs.Pos(), "invalid shift count")
		}
		return b.literal(rhs.Pos(), vm.Integer(int(min(n, 64))))
	}
	// Dynamic negative signed counts must still panic in the VM.
	y := b.expr(rhs)
	if !b.typeOf(rhs).WideUnsigned() {
		return y
	}
	d := b.temporary(pos, engine.Integer)
	b.emit(pos, engine.OpShiftCount, d, y, 0)
	return d
}

func (b *emitter) convert(pos token.Pos, from, to engine.Kind, x engine.Reg) engine.Reg {
	if from.IsChannel() && to.IsChannel() {
		return x
	}
	switch {
	case from == to, from == engine.UntypedNil,
		from == engine.Float32Kind && to == engine.Floating, from == engine.Complex64Kind && to == engine.Complex128Kind,
		from.IsInteger() && to.IsInteger() && !to.Narrow():
		return x
	}
	d := b.temporary(pos, to)
	var op engine.Opcode
	switch {
	case to == engine.Complex64Kind:
		b.emit(pos, engine.OpComplex64, d, x, 0)
		return d
	case to == engine.Float32Kind:
		b.emit(pos, engine.OpFloat32, d, x, engine.Reg(from))
		return d
	case from.IsInteger() && to.IsInteger():
		b.emit(pos, engine.OpNarrow, d, x, engine.Reg(to))
		return d
	case from.IsInteger() && to == engine.Floating:
		op = vm.I2F
		if from.WideUnsigned() {
			op = engine.OpU2F
		}
	case from.IsFloat() && to.IsInteger():
		op = vm.F2I
		if to.WideUnsigned() {
			op = engine.OpF2U
		}
	case from.IsInteger() && to == engine.Text:
		op = engine.OpIntegerString
	case from == engine.Text && to == engine.ByteSlice:
		op = engine.OpStringBytes
	case from == engine.Text && to == engine.RuneSlice:
		op = engine.OpStringRunes
	case from == engine.ByteSlice && to == engine.Text:
		op = engine.OpBytesString
	case from == engine.RuneSlice && to == engine.Text:
		op = engine.OpRunesString
	default:
		b.fail(pos, "unsupported conversion %s to %s", from, to)
	}
	b.emit(pos, op, d, x, 0)
	b.narrow(pos, to, d)
	return d
}

func minmaxOp(k engine.Kind, small bool) vm.ExecOpcode {
	lo, hi := vm.IMin, vm.IMax
	switch {
	case k.IsFloat():
		lo, hi = vm.FMin, vm.FMax
	case k == engine.Text:
		lo, hi = vm.SMin, vm.SMax
	case k.WideUnsigned():
		lo, hi = vm.UMin, vm.UMax
	}
	if small {
		return lo
	}
	return hi
}

// The compiler folds constant calls. Dynamic operands use Go's min and
// max for their NaN and signed-zero rules, including named float types.
func (b *emitter) minmax(t *ast.CallExpr, isMin bool) engine.Reg {
	k, pos := b.typeOf(t), callPos(t)
	args := b.callArgs(t.Args)
	d := b.temporary(pos, k)
	b.move(pos, d, args[0].Index, k)
	op := minmaxOp(k, isMin)
	for _, a := range args[1:] {
		b.emit(pos, op, d, d, a.Index)
	}
	return d
}

func (b *emitter) interfaceType(pos token.Pos, typ types.Type) engine.Reg {
	return b.literal(pos, engine.Slot{X: b.descriptor(pos, types.Unalias(types.Default(typ)))})
}

func (b *emitter) box(pos token.Pos, typ types.Type, src engine.Reg) engine.Reg {
	if types.IsInterface(typ) || typ == types.Typ[types.UntypedNil] {
		return src
	}
	d := b.alloc(pos)
	b.emit(pos, engine.OpInterfaceBox, d, src, b.interfaceType(pos, typ))
	return d
}

// The source may be a tuple from a call, map lookup or type assertion.
func (b *emitter) assigned(start engine.Reg, exprs []ast.Expr, i int, dst engine.Kind) engine.Reg {
	src := start + engine.Reg(i)
	if !dst.IsInterface() {
		return src
	}
	return b.boxArgument(exprs, i, src)
}

// A single multi-result expression supplies all arguments in source order.
func (b *emitter) argumentType(exprs []ast.Expr, i int) types.Type {
	typ := b.info.TypeOf(exprs[min(i, len(exprs)-1)])
	if tuple, ok := typ.(*types.Tuple); ok {
		typ = tuple.At(i).Type()
	}
	return typ
}

func (b *emitter) boxArgument(exprs []ast.Expr, i int, src engine.Reg) engine.Reg {
	e := exprs[min(i, len(exprs)-1)]
	if t, ok := b.info.TypeOf(e).(*types.Tuple); ok {
		return b.box(e.Pos(), t.At(i).Type(), src)
	}
	return b.boxExpr(e, src)
}

// Built-in constants have the same dynamic type and value in every instance.
// Defined types still need their instance's descriptor and method set.
func (b *emitter) boxExpr(e ast.Expr, src engine.Reg) engine.Reg {
	typ, v := b.info.TypeOf(e), b.info.Types[e].Value
	if v == nil {
		return b.box(e.Pos(), typ, src)
	}
	t, ok := types.Unalias(types.Default(typ)).(*types.Basic)
	if !ok || t.Info()&types.IsComplex != 0 {
		return b.box(e.Pos(), typ, src)
	}
	return b.boxConstant(e.Pos(), t, v)
}

func (b *emitter) boxConstant(pos token.Pos, t *types.Basic, v constant.Value) engine.Reg {
	// Keep the same type registration as a nonconstant operand. Reflection
	// may need a script pointer to the element even after folding the box.
	k := b.descriptor(pos, t).Kind
	x := engine.Slot{X: engine.UnboxConstant(b.constantSlot(pos, v, k), k)}
	return b.keyedLiteral(pos, x, engine.Literal{Boxed: k, Val: x})
}

func (b *emitter) boxTuple(start engine.Reg, exprs []ast.Expr, dst *types.Tuple) engine.Reg {
	for i := range dst.Len() {
		if !types.IsInterface(dst.At(i).Type()) {
			continue
		}
		value := b.assigned(start, exprs, i, engine.AnyKind)
		// An individual operand may refer to a local or constant. Only
		// the contiguous result block of a tuple is ours to overwrite.
		if dst.Len() == 1 {
			return value
		}
		b.move(exprs[0].Pos(), start+engine.Reg(i), value, engine.AnyKind)
	}
	return start
}

func (b *emitter) equal(pos token.Pos, op token.Token, dst engine.Reg, left, right ast.Expr, x, y engine.Reg) {
	k := b.typeOf(left)
	if k.IsInterface() || types.IsInterface(b.info.TypeOf(right)) {
		k = engine.AnyKind
		x = b.boxExpr(left, x)
		y = b.boxExpr(right, y)
	} else if k == engine.UntypedNil {
		k = b.typeOf(right)
		x, y = y, x
	}
	if k == engine.Structure || k.ScriptArray() {
		// Match interface and map comparisons, including blank fields,
		// nested records and short-circuiting dynamic comparisons.
		b.planned(pos, dst, &engine.EqualPlan{Dst: dst, Left: x, Right: y, Kind: k, Fields: b.keyFields(pos, b.info.TypeOf(left), k), Equal: op == token.EQL})
		return
	}
	b.binary(pos, k, op, dst, x, y)
}

func (b *emitter) typeAssertion(t *ast.TypeAssertExpr) engine.Reg {
	return b.emitAssertion(t, false)
}

func (b *emitter) emitAssertion(t *ast.TypeAssertExpr, discard bool) engine.Reg {
	op, n := engine.OpAssert, 1
	if _, ok := b.info.TypeOf(t).(*types.Tuple); ok {
		op, n = engine.OpAssertOK, 2
	}
	dst := b.reserve(t.Pos(), n)
	src := b.expr(t.X)
	site := b.assertionSite(t.Lparen, t.X, t.Type, discard)
	b.emit(t.Lparen, op, dst, src, site)
	return dst
}

// The target descriptor is shared. Keep the diagnostic source name and
// whether the first result is discarded on the individual site literal.
// Both fields survive bytecode reload.
func (b *emitter) assertionSite(pos token.Pos, src, target ast.Expr, discard bool) engine.Reg {
	from := types.Unalias(b.info.TypeOf(src))
	to := types.Unalias(b.info.TypeOf(target))
	t := b.descriptor(pos, to)
	site := engine.Slot{X: t, Text: runtimeTypeName(from), B: discard && t.Kind == engine.Structure}
	if types.Identical(from, to) {
		site.Text = "interface"
	}
	return b.literal(pos, site)
}

func (b *emitter) arrayAddress(e ast.Expr) (engine.Reg, engine.Reg) {
	return b.arrayOwner(e, nil)
}

func (b *emitter) arrayOwner(e ast.Expr, dst *target) (engine.Reg, engine.Reg) {
	if b.typeOf(e) == engine.PointerKind {
		return b.snapshot(e), 0
	}
	switch x := b.variableExpr(e).(type) {
	case *ast.SelectorExpr:
		return b.fieldTarget(x, dst)
	case *ast.CompositeLit:
		addr := b.alloc(e.Pos())
		b.emit(e.Pos(), engine.OpLocalAddr, addr, b.expr(e), 0)
		return addr, 0
	}
	return b.targetOwner(e, dst), 0
}

// Indexing and ranging over an array pointer use the array's length and
// element type. Evaluate the pointer itself only when the language requires it.
func (b *emitter) arrayBehind(e ast.Expr) engine.Kind {
	elem := b.info.TypeOf(e).Underlying().(*types.Pointer).Elem()
	k := b.kind(elem, e.Pos())
	if !k.IsArray() {
		b.fail(e.Pos(), "expected a pointer to an array")
	}
	return k
}

// With no value variable, range skips evaluating arrays whose length is
// constant. A nonconstant call or receive makes evaluation mandatory.
func (b *emitter) constantArrayLen(e ast.Expr) bool {
	constant := true
	ast.Inspect(e, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			if b.info.Types[x].Value != nil {
				return false
			}
			if !b.info.Types[x.Fun].IsType() {
				constant = false
			}
		case *ast.UnaryExpr:
			if x.Op == token.ARROW {
				constant = false
			}
		}
		return constant
	})
	return constant
}

func (b *emitter) convertArray(t *ast.CallExpr, k engine.Kind) engine.Reg {
	pos := callPos(t)
	ptr := k == engine.PointerKind
	if ptr {
		k = b.arrayBehind(t)
	}
	src := b.expr(t.Args[0])
	dst := b.alloc(pos)
	return b.planned(pos, dst, &engine.ArrayCast{Kind: k, Dst: dst, Src: src, Pointer: ptr})
}

func (b *emitter) arrayData(pos token.Pos, addr, field engine.Reg, op engine.Opcode) engine.Reg {
	d := b.alloc(pos)
	b.emit(pos, op, d, addr, field)
	return d
}

func (b *emitter) sliceSource(e ast.Expr) (engine.Reg, engine.Reg, engine.Kind) {
	k := b.typeOf(e)
	if k.IsSlice() || k == engine.Text {
		return b.snapshot(e), 0, k
	}
	if k == engine.PointerKind {
		k = b.arrayBehind(e)
	}
	addr, field := b.arrayAddress(e)
	return addr, field, k
}

func (b *emitter) arrayPointer(pos token.Pos, addr engine.Reg, k engine.Kind) engine.Reg {
	if !k.IsArray() {
		return addr
	}
	return b.arrayData(pos, addr, 0, engine.OpArrayAddr)
}

// Only local var declarations qualify. Initializers, parameters and named
// array types keep their ordinary array storage.
func (c *compiler) zeroArrayCandidate(v *ast.ValueSpec, parents []ast.Node) types.Object {
	if len(v.Names) != 1 || len(v.Values) != 0 || len(parents) < 2 {
		return nil
	}
	if _, ok := parents[len(parents)-2].(*ast.DeclStmt); !ok {
		return nil
	}
	obj := c.info.Defs[v.Names[0]]
	if obj == nil {
		return nil
	}
	if _, ok := obj.Type().(*types.Array); !ok {
		return nil
	}
	return obj
}

// An uninitialized array used solely for a prefix slice needs no array
// identity. Named arrays and sites that could repeat keep array semantics.
func (c *compiler) prefixUse(id *ast.Ident, parents []ast.Node) bool {
	expr, ok := parents[len(parents)-1].(*ast.SliceExpr)
	if !ok || expr.X != id {
		return false
	}
	if expr.Low != nil {
		low := c.info.Types[expr.Low].Value
		if low == nil || constant.Sign(low) != 0 {
			return false
		}
	}
	for _, p := range parents {
		switch p.(type) {
		case *ast.ForStmt, *ast.RangeStmt, *ast.FuncLit:
			return false
		}
	}
	return true
}

func (b *emitter) makePrefix(t *ast.SliceExpr) engine.Reg {
	pos := t.Lbrack
	array := b.typeOf(t.X)
	n := b.literal(pos, engine.Slot{I: array.ArrayLen()})
	capacity := n
	if t.High != nil {
		n = b.snapshot(t.High)
	}
	if t.Max != nil {
		capacity = b.expr(t.Max)
		// A smaller capacity is legal, but this optimization cannot expose
		// storage beyond the original array.
		if b.info.Types[t.Max].Value == nil {
			b.planned(pos, 0, &engine.BoundsCheck{Op: engine.CheckPrefix, Kind: array, Limit: capacity})
		}
	}
	d := b.alloc(pos)
	b.makeSequence(pos, b.info.TypeOf(t), b.typeOf(t).Sequence(), d, n, capacity)
	return d
}

// A slice of a locally allocated, unnamed array uses allocation diagnostics.
// Follow local aliases only. Escaping pointers can have a different origin.
func (b *emitter) localArray(e ast.Expr) bool {
	for e != nil {
		switch x := ast.Unparen(e).(type) {
		case *ast.Ident:
			obj := b.info.ObjectOf(x)
			if _, ok := b.locals[obj]; !ok || outerVar(b.scope, obj) {
				return false
			}
			if _, ok := types.Unalias(obj.Type()).(*types.Array); ok {
				return true
			}
			if !isPointer(obj.Type()) || b.captured[obj] {
				return false
			}
			e = b.viewOrigins[obj]
		case *ast.StarExpr:
			e = x.X
		case *ast.UnaryExpr:
			if x.Op != token.AND {
				return false
			}
			e = x.X
		case *ast.CompositeLit:
			return true
		case *ast.CallExpr:
			fn, ok := b.callObject(x.Fun).(*types.Builtin)
			return ok && fn.Name() == "new"
		default:
			return false
		}
	}
	return false
}

// Machine-width unsigned indexes use the same register as int. Only
// nonconstant operands can lose the high bit's meaning on conversion.
func (b *emitter) unsignedBound(e ast.Expr) bool {
	return e != nil && b.info.Types[e].Value == nil && b.typeOf(e).WideUnsigned()
}

func (b *emitter) sequenceBound(pos token.Pos, k engine.Kind, src engine.Reg, capacity bool) engine.Reg {
	if k.IsArray() {
		return b.literal(pos, engine.Slot{I: k.ArrayLen()})
	}
	op := k.Sequence().Length
	if capacity && k != engine.Text {
		op = k.Sequence().Capacity
	}
	n := b.temporary(pos, engine.Integer)
	b.emit(pos, op, n, src, 0)
	return n
}

func (b *emitter) checkUnsignedIndex(pos token.Pos, k engine.Kind, src, index engine.Reg) {
	n := b.sequenceBound(pos, k, src, false)
	b.planned(pos, 0, &engine.BoundsCheck{Op: engine.CheckIndex, Lo: index, Size: n})
}

// The Go slice operator checks the outer bound first. Defer signed errors
// to it, except that an array bound must report length instead of capacity.
func (b *emitter) checkSliceBounds(t *ast.SliceExpr, k engine.Kind, src, lo, hi, limit engine.Reg) {
	full := t.Slice3
	if k.IsArray() && b.localArray(t.X) {
		if !full {
			limit = b.literal(t.Pos(), engine.Slot{I: k.ArrayLen()})
		}
		b.planned(t.Lbrack, 0, &engine.BoundsCheck{Op: engine.CheckLocalArray, Kind: k, Lo: lo, Hi: hi, Limit: limit})
		return
	}
	low, high, last := b.unsignedBound(t.Low), b.unsignedBound(t.High), b.unsignedBound(t.Max)
	expr := t.High
	if full {
		expr = t.Max
	}
	if !low && !high && !last && (!k.IsArray() || expr == nil || b.info.Types[expr].Value != nil) {
		return
	}
	n := b.sequenceBound(t.Pos(), k, src, true)
	b.planned(t.Lbrack, 0, &engine.BoundsCheck{
		Op: engine.CheckSlice, Kind: k, Size: n, Lo: lo, Hi: hi, Limit: limit,
		Full: full, LowWide: low, HighWide: high, LimitWide: last,
	})
}

func (b *emitter) sliceExpr(t *ast.SliceExpr) engine.Reg {
	if id, ok := t.X.(*ast.Ident); ok && b.prefixArrays[b.info.Uses[id]] {
		return b.makePrefix(t)
	}
	pos := t.Lbrack
	x, field, k := b.sliceSource(t.X)
	var low, high, limit engine.Reg
	if t.Low != nil {
		low = b.snapshot(t.Low)
	} else {
		low = b.literal(pos, vm.Integer(0))
	}
	if t.High != nil {
		high = b.snapshot(t.High)
	} else if k.IsArray() {
		high = b.literal(pos, vm.Integer(k.ArrayLen()))
	} else {
		high = b.alloc(pos)
		b.emit(pos, k.Sequence().Length, high, x, 0)
	}
	if t.Max != nil {
		limit = b.expr(t.Max)
	}
	d := b.alloc(pos)
	if k.IsArray() {
		x = b.arrayData(pos, x, field, engine.OpArrayView)
	}
	b.checkSliceBounds(t, k, x, low, high, limit)
	return b.planned(pos, d, &engine.SequenceCall{Kind: k.SequenceKind(), Op: "slice", Dst: d, Src: x, Lo: low, Hi: high, Limit: limit, Full: t.Slice3})
}

func (b *emitter) sequenceCall(name string, t *ast.CallExpr) engine.Reg {
	pos := callPos(t)
	args := b.callArgs(t.Args)
	k, src := args[0].Kind, args[0].Index
	if name == "clear" && k.IsMap() {
		b.emit(pos, engine.OpMapClear, src, 0, 0)
		return 0
	}
	d := b.alloc(pos)
	spread := t.Ellipsis.IsValid()
	if name == "append" && !spread && k.Sequence().Elem.IsInterface() {
		for i := 1; i < len(args); i++ {
			args[i].Index = b.boxArgument(t.Args, i, args[i].Index)
		}
	}
	if name == "append" && !spread && len(args) == 2 && !k.RecordSequence() {
		b.emit(pos, k.Sequence().Append, d, src, args[1].Index)
		return d
	}
	if len(args) == 2 && args[1].Kind == engine.Text && k == engine.ByteSlice {
		name += "String"
	}
	call := &engine.SequenceCall{Kind: k, Op: name, Dst: d, Src: src, Spread: spread, Args: make([]engine.Reg, len(args)-1)}
	for j, arg := range args[1:] {
		call.Args[j] = arg.Index
	}
	if k.RecordSequence() {
		call.Shape = b.elementShape(pos, b.argumentType(t.Args, 0))
	}
	return b.planned(pos, d, call)
}

// Named elements retain script identity, even if their storage is empty.
func isEmptyStruct(t types.Type) bool {
	s, ok := types.Unalias(t).(*types.Struct)
	return ok && s.NumFields() == 0
}

// Fill a fresh array or slice before publishing it. A keyed slice literal
// uses its highest initialized index, not the number of explicit elements.
func (b *emitter) sequenceLiteral(t *ast.CompositeLit, k engine.Kind) engine.Reg {
	pos, ops := t.Pos(), k.Sequence()
	dst := b.alloc(pos)
	pc := b.makeSequence(pos, b.info.TypeOf(t), ops, dst, 0, 0)
	boxed := ops.Elem.IsInterface()
	size, index := 0, 0
	limit := engine.SliceLimit(ops.Elem == engine.ByteKind)
	if ops.Elem == engine.EmptyRecord {
		limit = math.MaxInt
	}
	if k.IsArray() {
		size = k.ArrayLen()
	}
	for _, item := range t.Elts {
		if kv, ok := item.(*ast.KeyValueExpr); ok {
			i, ok := constant.Int64Val(constant.ToInt(b.info.Types[kv.Key].Value))
			if !ok || i >= int64(limit) {
				b.fail(kv.Key.Pos(), "slice index exceeds limit")
			}
			index, item = int(i), kv.Value
		}
		if index >= limit {
			b.fail(item.Pos(), "slice length exceeds limit")
		}
		value := b.expr(item)
		if boxed {
			value = b.boxExpr(item, value)
		}
		b.emit(item.Pos(), ops.Set, dst, b.literal(item.Pos(), vm.Integer(index)), value)
		index++
		size = max(size, index)
	}
	n := b.literal(pos, vm.Integer(size))
	b.f.Code[pc].A, b.f.Code[pc].B = n, n
	return dst
}

func (c *compiler) elementShape(pos token.Pos, t types.Type) *engine.RecordShape {
	if p, ok := t.Underlying().(*types.Pointer); ok {
		t = p.Elem()
	}
	elem := t.Underlying().(interface{ Elem() types.Type }).Elem()
	return c.recordShape(elem.Underlying(), pos)
}

// Shape is a compile-time property. A nil slice carries no backing storage
// from which to infer its zero element.
func (b *emitter) makeSequence(pos token.Pos, typ types.Type, ops *engine.SequenceOps, dst, n, capacity engine.Reg) int {
	if ops.Elem.ShapedElement() {
		shape := b.elementShape(pos, typ)
		b.move(pos, dst, b.literal(pos, engine.Slot{X: shape}), engine.AnyKind)
	}
	return b.emit(pos, ops.Make, dst, n, capacity)
}

// Cache the zero value by Go type before following pointer fields. The
// immutable template contains no go/types objects and can be shared by instances.
func (c *compiler) recordShape(t types.Type, pos token.Pos) *engine.RecordShape {
	if shape := c.recordShapes[t]; shape != nil {
		return shape
	}
	// A nested array has one array field in the layout. Its runtime
	// representation stays a plain array, with no wrapper per element.
	width := 1
	st, _ := t.(*types.Struct)
	if st != nil {
		width = st.NumFields()
	}
	if width >= math.MaxUint16 {
		c.fail(pos, "too many fields")
	}
	if c.recordShapes == nil {
		c.recordShapes = make(map[types.Type]*engine.RecordShape)
	}
	shape := &engine.RecordShape{Zero: make(engine.Fields, width), Slots: width}
	c.recordShapes[t] = shape
	for i := range width {
		typ := t
		if st != nil {
			typ = st.Field(i).Type()
		}
		k := c.kind(typ, pos)
		switch {
		case k == engine.Structure:
			child := c.recordShapes[typ.Underlying()]
			shape.Slots += child.Slots
			shape.Zero[i].X = child.Zero
		case k.IsArray():
			elem := c.aggregateShape(pos, typ, k)
			shape.Slots += elem.ArraySlots(k.ArrayLen())
			if shape.Slots <= engine.MaxSlots {
				shape.Zero[i] = k.ZeroSlot(elem)
			}
		}
		if shape.Slots > engine.MaxSlots {
			c.fail(pos, "record size exceeds slot limit")
		}
	}
	return shape
}

func (b *emitter) zero(pos token.Pos, dst engine.Reg, typ types.Type) {
	switch u := typ.Underlying().(type) {
	case *types.Struct:
		if u == reflectAPI.value.Underlying() {
			b.emit(pos, vm.Zero, dst, 0, 0)
			return
		}
		template := b.literal(pos, engine.Slot{X: b.recordShape(u, pos)})
		b.emit(pos, engine.OpNewRecord, dst, template, 0)
	case *types.Array:
		k := b.kind(u, pos)
		if k.RecordArray() {
			b.planned(pos, dst, &engine.RecordZero{Dst: dst, Kind: k, Shape: b.elementShape(pos, u)})
		} else {
			b.emitKind(pos, engine.OpArrayZero, dst, k)
		}
	default:
		b.emit(pos, vm.Zero, dst, 0, 0)
	}
}

// A literal owns its record. An assertion produces a snapshot or a new
// zero record, and a direct script call returns a snapshot even for named
// results. Only transfer these at their sole use.
// A conversion, field read, or saved argument may still alias a live value.
func (b *emitter) freshRecord(e ast.Expr, src engine.Reg) bool {
	if _, saved := b.saved[e]; saved {
		return false
	}
	switch x := ast.Unparen(e).(type) {
	case *ast.CompositeLit, *ast.TypeAssertExpr:
		return true
	case *ast.CallExpr:
		_, tuple := b.info.TypeOf(x).(*types.Tuple)
		if tuple || b.info.Types[x.Fun].IsType() || len(b.f.Code) == 0 {
			return false
		}
		last := b.f.Code[len(b.f.Code)-1]
		return last.Op == engine.OpCall && last.D == src
	}
	return false
}

func (b *emitter) recordLiteral(t *ast.CompositeLit, typ types.Type) engine.Reg {
	d := b.alloc(t.Pos())
	b.zero(t.Pos(), d, typ)
	for i, item := range t.Elts {
		parent, container := d, typ
		if kv, ok := item.(*ast.KeyValueExpr); ok {
			field := b.info.ObjectOf(kv.Key.(*ast.Ident))
			_, idx, _ := types.LookupFieldOrMethod(typ, false, field.Pkg(), field.Name())
			if len(idx) == 0 {
				b.fail(item.Pos(), "unknown field")
			}
			last := len(idx) - 1
			if last > 0 {
				parent, container = b.selectPath(kv.Pos(), registerRoot(typ, d), idx[:last], false, nil)
			}
			i, item = idx[last], kv.Value
		}
		value := b.expr(item)
		field := container.Underlying().(*types.Struct).Field(i)
		if field.Name() == "_" {
			continue
		}
		if types.IsInterface(field.Type()) {
			value = b.boxExpr(item, value)
		}
		b.emit(item.Pos(), engine.OpInitField, parent, engine.Reg(i), value)
	}
	return d
}

func (b *emitter) fieldPath(s *ast.SelectorExpr) []int {
	sel := b.info.Selections[s]
	if sel == nil || sel.Kind() != types.FieldVal {
		b.fail(s.Pos(), "expected a field selection")
	}
	return sel.Index()
}

// A selector can start from a source expression or the first register
// in a synthetic method wrapper. The root is evaluated exactly once.
type selectionRoot struct {
	typ  types.Type
	expr ast.Expr
	src  engine.Reg
	dst  *target
}

func registerRoot(typ types.Type, r engine.Reg) selectionRoot {
	return selectionRoot{typ: typ, src: r}
}

func (b *emitter) root(x ast.Expr) selectionRoot {
	return selectionRoot{typ: b.info.TypeOf(x), expr: x}
}

// go/types supplies every embedded field along the selection path. A
// pointer on that path starts a new owner, even for an unaddressable outer
// value such as makeOuter().Inner.Method().
func (b *emitter) selectPath(pos token.Pos, root selectionRoot, path []int, address bool, out *engine.Reg) (engine.Reg, types.Type) {
	typ := root.typ
	lastPointer := -1
	src := root.src
	if !address && root.expr != nil {
		src = b.expr(root.expr)
	}
	for i, index := range path {
		ptr, indirect := typ.Underlying().(*types.Pointer)
		if indirect {
			typ = ptr.Elem()
		}
		if !address {
			var dst engine.Reg
			switch {
			case out != nil && i == len(path)-1:
				dst = *out
			case indirect:
				dst = b.scratch(pos)
			default:
				dst = b.alloc(pos)
			}
			if indirect {
				b.emit(pos, engine.OpReadRef, dst, src, engine.Reg(index+1))
			} else {
				b.emit(pos, engine.OpGetField, dst, src, engine.Reg(index))
			}
			src = dst
		}
		typ = typ.Underlying().(*types.Struct).Field(index).Type()
		if isPointer(typ) {
			lastPointer = i
		}
	}
	if address {
		if lastPointer >= 0 {
			src, _ = b.selectPath(pos, root, path[:lastPointer+1], false, nil)
		} else if root.expr != nil {
			src = b.targetOwner(root.expr, root.dst)
		}
		for _, index := range path[lastPointer+1:] {
			if dst := root.dst; dst != nil {
				dst.owner = &target{pos: pos, owner: dst.owner, base: src, index: engine.Reg(index + 1)}
			} else {
				src = b.fieldAddress(pos, src, engine.Reg(index+1))
			}
		}
	}
	return src, typ
}

func (b *emitter) fieldTarget(s *ast.SelectorExpr, dst *target) (engine.Reg, engine.Reg) {
	path := b.fieldPath(s)
	root := b.root(s.X)
	root.dst = dst
	owner, _ := b.selectPath(s.Pos(), root, path[:len(path)-1], true, nil)
	return owner, engine.Reg(path[len(path)-1] + 1)
}

func (b *emitter) fieldAddress(pos token.Pos, owner, index engine.Reg) engine.Reg {
	dst := b.scratch(pos)
	b.emit(pos, engine.OpFieldAddr, dst, owner, index)
	return dst
}

// A computed pointer is already a snapshot. Only freeze an operand that
// later argument evaluation or a parallel assignment could overwrite.
func (b *emitter) pointerSnapshot(e ast.Expr) engine.Reg {
	live := b.temps.Live(regalloc.Whole)
	src := b.expr(e)
	if id, ok := ast.Unparen(e).(*ast.Ident); ok && b.stablePointerParam(b.info.Uses[id]) {
		return src
	}
	if b.temps.Live(regalloc.Whole) > live {
		return src
	}
	d := b.scratch(e.Pos())
	b.move(e.Pos(), d, src, engine.PointerKind)
	return d
}

// Receivers use frame indices or shared cells, never pointers into a growing stack.
func (b *emitter) address(e ast.Expr) engine.Reg {
	if isPointer(b.info.TypeOf(e)) {
		return b.pointerSnapshot(e)
	}
	if star, ok := ast.Unparen(e).(*ast.StarExpr); ok {
		return b.pointerSnapshot(star.X)
	}
	e = b.variableExpr(e)
	if _, ok := e.(*ast.IndexExpr); ok {
		return b.addressOf(e)
	}
	if sel, ok := e.(*ast.SelectorExpr); ok {
		owner, index := b.fieldTarget(sel, nil)
		return b.fieldAddress(e.Pos(), owner, index)
	}
	id, ok := e.(*ast.Ident)
	if !ok {
		b.fail(e.Pos(), "pointer receiver requires a variable")
	}
	dst := b.target(id, false)
	if dst.cell {
		return dst.base
	}
	addr := b.alloc(e.Pos())
	op := engine.OpLocalAddr
	if dst.global {
		op = engine.OpGlobalAddr
	}
	b.emit(e.Pos(), op, addr, dst.base, 0)
	return addr
}

func (b *emitter) readRef(pos token.Pos, addr, field engine.Reg) engine.Reg {
	d := b.scratch(pos)
	b.emit(pos, engine.OpReadRef, d, addr, field)
	return d
}

func (b *emitter) method(e ast.Expr, dst engine.Reg) {
	defer b.temps.Restore(b.temps.Mark())
	s := instanceBase(e).(*ast.SelectorExpr)
	sel := b.info.Selections[s]
	if sel == nil || sel.Kind() != types.MethodVal {
		b.fail(e.Pos(), "unsupported method expression")
	}
	b.receiver(e.Pos(), sel, b.root(s.X), dst)
}

func (b *emitter) receiver(pos token.Pos, sel *types.Selection, root selectionRoot, dst engine.Reg) {
	typ := sel.Obj().Type().(*types.Signature).Recv().Type()
	path := sel.Index()
	first := b.pc()
	src, actual := b.selectPath(pos, root, path[:len(path)-1], isPointer(typ), nil)
	if ptr, ok := typ.Underlying().(*types.Pointer); ok {
		if _, array := ptr.Elem().Underlying().(*types.Array); array {
			src = b.arrayData(pos, src, 0, engine.OpArrayAddr)
		}
	} else if isPointer(actual) {
		src = b.readRef(pos, src, 0)
	}
	b.placeOperand(pos, first, dst, src, b.kind(typ, pos))
}

func (c *compiler) aggregateShape(pos token.Pos, t types.Type, k engine.Kind) *engine.RecordShape {
	if k == engine.Structure {
		return c.recordShape(t.Underlying(), pos)
	}
	if k.RecordArray() {
		return c.elementShape(pos, t)
	}
	return nil
}

// Missing map entries and closed channels yield empty slots. Materialize
// the declared zero aggregate only for missing values, including comma-ok.
func (b *emitter) ensureAggregate(e ast.Expr, dst engine.Reg) {
	typ := b.argumentType([]ast.Expr{e}, 0)
	switch u := typ.Underlying().(type) {
	case *types.Struct:
		if u == reflectAPI.value.Underlying() {
			return
		}
	case *types.Array:
	default:
		return
	}
	k := b.kind(typ, e.Pos())
	b.planned(e.Pos(), dst, &engine.RecordZero{Dst: dst, Kind: k, Shape: b.aggregateShape(e.Pos(), typ, k), Missing: k.IsArray()})
}

func (c *compiler) arrayElement(t types.Type, pos token.Pos) engine.Kind {
	switch t.Underlying().(type) {
	case *types.Array:
		return engine.ArrayKind
	case *types.Slice, *types.Map, *types.Chan:
		return c.referenceKind(t, pos, engine.ReferenceKind)
	}
	if isEmptyStruct(t) {
		return engine.EmptyRecord
	}
	if k := c.kind(t, pos); k.ArrayOps() != nil {
		return k
	}
	return engine.Void
}

func (c *compiler) mapKind(m *types.Map, pos token.Pos) engine.Kind {
	key := c.kind(m.Key(), pos)
	if key.IsArray() {
		key = engine.ArrayKind
	}
	if !key.IsScalar() && !key.BoxedKey() {
		return engine.Void
	}
	var elem engine.Kind
	switch m.Elem().Underlying().(type) {
	case *types.Map, *types.Signature, *types.Chan, *types.Array:
		// A recursive map has no finite expansion. The descriptor retains
		// the precise type while the entry keeps the entire reference.
		elem = c.referenceKind(m.Elem(), pos, engine.ReferenceKind)
	default:
		elem = c.kind(m.Elem(), pos)
		switch elem {
		case engine.Structure:
			if isEmptyStruct(m.Elem()) {
				elem = engine.EmptyRecord
			}
		case engine.OpaqueKind, engine.ReflectValueKind:
			return engine.Void
		}
	}
	return key<<8 | elem
}

func (b *emitter) keyOperand(pos token.Pos, container, key types.Type, src engine.Reg) engine.Reg {
	typ := container.Underlying().(*types.Map).Key()
	switch k := b.kind(typ, pos); {
	case k.IsInterface():
		return b.box(pos, key, src)
	case k.BoxedKey():
		return b.box(pos, typ, src)
	}
	return src
}

func (b *emitter) indexOperands(i *ast.IndexExpr, snapshot bool) (engine.Reg, engine.Reg) {
	eval := b.expr
	if snapshot {
		eval = b.snapshot
	}
	m, key := eval(i.X), eval(i.Index)
	container := b.info.TypeOf(i.X)
	if _, ok := container.Underlying().(*types.Map); ok {
		key = b.keyOperand(i.Index.Pos(), container, b.info.TypeOf(i.Index), key)
	}
	return m, key
}

func (b *emitter) readMap(index *ast.IndexExpr, dst engine.Reg, op engine.Opcode) {
	m, key := b.indexOperands(index, false)
	b.emit(index.Lbrack, op, dst, m, key)
	b.ensureAggregate(index, dst)
}

// Map entries are not addressable. Snapshot a record on insertion so a
// later field assignment to its source cannot change the stored value.
func (b *emitter) writeMap(pos token.Pos, typ engine.Kind, m, key, value engine.Reg) {
	if typ.Elem() == engine.Structure {
		value = b.freeze(pos, value, engine.Structure)
	}
	b.emit(pos, engine.OpMapSet, m, key, value)
}

// A comma-ok lookup writes adjacent registers and evaluates the index once.
func (b *emitter) mapLookup(expr ast.Expr) (engine.Reg, bool) {
	index, ok := ast.Unparen(expr).(*ast.IndexExpr)
	if !ok || !b.typeOf(index.X).IsMap() {
		return 0, false
	}
	dst := b.reserve(index.Pos(), 2)
	b.readMap(index, dst, engine.OpMapGetOK)
	return dst, true
}

// Use the native map iterator, not a key snapshot: deletion before a visit
// suppresses that entry and NaN keys cannot be looked up a second time.
// Iterator state belongs to the activation and survives one-step resumes.
func (b *emitter) rangeMap(t *ast.RangeStmt, typ *types.Map, label string) {
	pos := t.Pos()
	m := b.expr(t.X)
	iter := b.alloc(pos)
	b.emit(pos, engine.OpMapIter, iter, m, 0)
	// Store the continuation flag followed by only the requested results.
	arity := 0
	switch {
	case t.Value != nil:
		arity = 2
	case t.Key != nil:
		arity = 1
	}
	ok := b.reserve(pos, 1+arity)
	b.begin(true, label)
	start := b.pc()
	b.emit(pos, engine.OpMapNext, ok, iter, engine.Reg(arity))
	b.flow.breaks = []int{b.emit(pos, vm.False, 0, ok, 0)}
	b.rangeValues(t, ok+1, ok+2, typ.Key(), typ.Elem())
	b.stmt(t.Body)
	b.patchAll(b.flow.continues)
	b.emit(pos, vm.Jump, start, 0, 0)
	b.end()
	b.emit(pos, vm.Zero, iter, 0, 0)
}

func (c *compiler) keyFields(pos token.Pos, typ types.Type, k engine.Kind) []engine.KeyField {
	if k.RecordArray() {
		typ = typ.Underlying().(*types.Array).Elem()
		if k.ArrayElem() == engine.ArrayKind {
			inner := c.kind(typ, pos)
			return []engine.KeyField{{Kind: inner, Fields: c.keyFields(pos, typ, inner)}}
		}
	} else if k != engine.Structure {
		return nil
	}
	st := typ.Underlying().(*types.Struct)
	fields := make([]engine.KeyField, st.NumFields())
	for i := range fields {
		f := st.Field(i)
		if f.Name() == "_" {
			continue
		}
		child := c.kind(f.Type(), pos)
		fields[i] = engine.KeyField{Kind: child, Fields: c.keyFields(pos, f.Type(), child)}
	}
	return fields
}
