package compiler

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/vm"
)

type targetMode uint8

const (
	targetBlank targetMode = iota // Also the omitted key or value of a range.
	targetLocal
	targetCell
	targetGlobal
	targetIndirect
	targetIndex
)

// An indexed target keeps the subscript in index for every container.
// Arrays also retain the field offset of the variable that owns the data.
type target struct {
	owner                   *target
	pos                     token.Pos
	mode                    targetMode
	unsigned                bool
	base, index, arrayField engine.Reg
	k, seq                  engine.Kind
}

// Shared locations retain their normal assignment and storage semantics.
func (d target) localRecord() bool {
	return d.k == engine.Structure && d.mode == targetLocal
}

func (b *emitter) snapshot(e ast.Expr) engine.Reg {
	defer b.temps.Restore(b.temps.Mark())
	return b.freeze(e.Pos(), b.expr(e), b.typeOf(e))
}

// A frozen value must survive later writes or calls that outlive its operands.
func (b *emitter) freeze(pos token.Pos, src engine.Reg, k engine.Kind) engine.Reg {
	dst := b.alloc(pos)
	b.move(pos, dst, src, k)
	return dst
}

func (b *emitter) identTarget(t *ast.Ident, declare bool) target {
	if t.Name == "_" {
		return target{}
	}
	obj := b.info.ObjectOf(t)
	k := b.kind(obj.Type(), t.Pos())
	if h := b.hosts[obj]; h.address != nil {
		return target{mode: targetIndirect, base: b.hostAddress(t.Pos(), h), k: k}
	}
	if index, ok := b.globals[obj]; ok {
		return target{mode: targetGlobal, base: index, k: k}
	}
	dst := b.localTarget(obj, k)
	if dst.mode == targetCell && declare {
		b.zero(t.Pos(), dst.base, obj.Type())
		b.emit(t.Pos(), engine.OpBox, dst.base, dst.base, 0)
	}
	return dst
}

func (b *emitter) localTarget(obj types.Object, k engine.Kind) target {
	mode := targetLocal
	if b.captured[obj] {
		mode = targetCell
	}
	return target{mode: mode, base: b.local(obj), k: k}
}

func (b *emitter) targetSequence(e ast.Expr) engine.Kind {
	return b.arraySequenceKind(e, b.typeOf(e))
}

func (b *emitter) indexTarget(t *ast.IndexExpr, freeze bool) target {
	seq := b.targetSequence(t.X)
	// Bounds checks may run after other writes. Keep each bracket's position.
	dst := target{pos: t.Lbrack, seq: seq, mode: targetIndex}
	dst.unsigned = !seq.IsMap() && b.unsignedBound(t.Index)
	if seq.IsArray() {
		// Array assignment targets the variable, even if an earlier assignment in this statement replaces its current value.
		dst.k = seq.ArrayElem()
		dst.base, dst.arrayField = b.arrayOwner(t.X, &dst)
		if freeze {
			dst.index = b.snapshot(t.Index)
		} else {
			dst.index = b.expr(t.Index)
		}
	} else {
		dst.base, dst.index = b.indexOperands(t, freeze)
		dst.k = b.typeOf(t)
	}
	return dst
}

func (b *emitter) target(e ast.Expr, freeze bool) target {
	switch t := b.variableExpr(e).(type) {
	case *ast.Ident:
		return b.identTarget(t, b.info.Defs[t] != nil)
	case *ast.StarExpr:
		return target{mode: targetIndirect, base: b.snapshot(t.X), k: b.typeOf(t)}
	case *ast.SelectorExpr:
		dst := target{pos: e.Pos(), mode: targetIndirect, k: b.typeOf(t)}
		dst.base, dst.index = b.fieldTarget(t, &dst)
		return dst
	case *ast.IndexExpr:
		return b.indexTarget(t, freeze)
	}
	b.fail(e.Pos(), "unsupported assignment target")
	return target{}
}

func (b *emitter) nestedTarget(e ast.Expr) (target, bool) {
	switch b.variableExpr(e).(type) {
	case *ast.IndexExpr, *ast.SelectorExpr:
		return b.target(e, true), true
	default:
		return target{}, false
	}
}

// Evaluate slice headers, indices and pointer operands once. Taking the
// address of an element or nested field can itself panic, so emit that part
// only at the corresponding write, after the RHS and earlier assignments.
func (b *emitter) targetOwner(e ast.Expr, dst *target) engine.Reg {
	if dst == nil || isPointer(b.info.TypeOf(e)) {
		return b.address(e)
	}
	parent, ok := b.nestedTarget(e)
	if !ok {
		return b.address(e)
	}
	dst.owner = &parent
	return 0
}

// Resolve after the RHS. A compound assignment reuses the same location
// and bounds check for both the load and the store.
func (b *emitter) resolveTarget(dst target) target {
	if dst.owner != nil {
		p := b.resolveTarget(*dst.owner)
		if p.mode == targetIndex {
			base := b.indexBase(p, engine.OpArrayView)
			dst.base = b.elementAddress(p.pos, p.seq, base, p.index)
		} else {
			dst.base = b.fieldAddress(p.pos, p.base, p.index)
		}
	}
	if dst.unsigned {
		b.checkUnsignedIndex(dst.pos, dst.seq, dst.base, dst.index)
	}
	return dst
}

// An array's storage depends on whether the element is addressed or edited.
func (b *emitter) indexBase(dst target, op engine.Opcode) engine.Reg {
	return b.arrayDataKind(dst.pos, dst.base, dst.arrayField, dst.seq, op)
}

func (b *emitter) write(pos token.Pos, dst target, x engine.Reg) {
	b.storeTarget(pos, b.resolveTarget(dst), x)
}

func (b *emitter) targetRead(pos, at token.Pos, op engine.Opcode, dst target) engine.Reg {
	x := b.alloc(pos)
	b.emit(at, op, x, dst.base, dst.index)
	return x
}

func (b *emitter) loadTarget(pos token.Pos, dst target) engine.Reg {
	switch dst.mode {
	case targetCell:
		return b.targetRead(pos, pos, engine.OpReadCell, dst)
	case targetIndirect:
		return b.readRef(pos, dst.base, dst.index)
	case targetGlobal:
		return b.targetRead(pos, pos, b.globalOps(dst.k).Load, dst)
	case targetIndex:
		if dst.seq.IsArray() {
			// The temporary holding the array is dead after this read.
			x := b.indexBase(dst, engine.OpArrayRead)
			b.emit(dst.pos, dst.seq.Sequence().Get, x, x, dst.index)
			return x
		}
		if dst.seq.IsMap() {
			return b.targetRead(pos, dst.pos, engine.OpMapGet, dst)
		}
		return b.targetRead(pos, dst.pos, dst.seq.Sequence().Get, dst)
	}
	return dst.base
}

func (b *emitter) storedValue(pos token.Pos, dst target, x engine.Reg) engine.Reg {
	if dst.k == engine.Structure && (dst.mode == targetIndirect || dst.mode == targetGlobal || dst.mode == targetCell || dst.seq.IsArray()) {
		return b.freeze(pos, x, engine.Structure)
	}
	return x
}

func (b *emitter) storeSequence(dst target, x engine.Reg) {
	if dst.seq.IsMap() {
		b.writeMap(dst.pos, dst.seq, dst.base, dst.index, x)
		return
	}
	base := b.indexBase(dst, engine.OpArrayEdit)
	b.emit(dst.pos, dst.seq.Sequence().Set, base, dst.index, x)
}

func (b *emitter) storeTarget(pos token.Pos, dst target, x engine.Reg) {
	x = b.storedValue(pos, dst, x)
	switch dst.mode {
	case targetCell:
		b.emit(pos, engine.OpWriteCell, dst.base, x, 0)
	case targetIndirect:
		b.emit(pos, engine.OpWriteRef, dst.base, dst.index, x)
	case targetGlobal:
		b.emit(pos, b.globalOps(dst.k).Store, dst.base, x, 0)
	case targetIndex:
		b.storeSequence(dst, x)
	case targetLocal:
		b.move(pos, dst.base, x, dst.k)
	}
}

// A single call already returns its values in consecutive registers.
func (b *emitter) values(pos token.Pos, exprs []ast.Expr, count int) engine.Reg {
	return b.valueList(pos, exprs, count, nil)
}

func (b *emitter) valueList(pos token.Pos, exprs []ast.Expr, count int, params *types.Tuple) engine.Reg {
	if len(exprs) == 1 {
		if count == 2 {
			if dst, ok := b.mapLookup(exprs[0]); ok {
				return dst
			}
		}
		return b.expr(exprs[0])
	}
	if count == 0 {
		return 0
	}
	start := b.valueBlock(pos, exprs, params)
	b.copyValues(start, exprs, params)
	return start
}

// The destination was reserved before evaluating the operands. Each copy
// frees its operand's scratch registers for the next expression.
func (b *emitter) copyValues(start engine.Reg, exprs []ast.Expr, params *types.Tuple) {
	mark := b.temps.Mark()
	for i, e := range exprs {
		dst := start + engine.Reg(i)
		first := b.pc()
		src := b.emitExpr(e, &dst)
		b.debugExpr(e, src)
		k := b.typeOf(e)
		src, k = b.assignmentArgument(e, i, src, k, params)
		b.placeOperand(e.Pos(), first, dst, src, k)
		b.temps.Restore(mark)
	}
}

func (b *emitter) assignmentArgument(e ast.Expr, i int, src engine.Reg, k engine.Kind, params *types.Tuple) (engine.Reg, engine.Kind) {
	if params == nil {
		return src, k
	}
	return b.argument(e, src, k, params.At(i).Type())
}

// An address just produced for one operand has no other consumers.
// Keep the read and its fault position, directing it to the reserved slot.
func (b *emitter) placeOperand(pos token.Pos, first, dst, src engine.Reg, k engine.Kind) {
	if first < b.pc() && k == engine.PointerKind {
		last := &b.f.Code[b.pc()-1]
		if last.Op == engine.OpFieldAddr && last.D == src {
			last.D = dst
			return
		}
	}
	b.move(pos, dst, src, k)
}

func (b *emitter) assign(pos token.Pos, lhs, rhs []ast.Expr) {
	// Freeze the target operands and evaluate every RHS before the first write.
	dst := make([]target, len(lhs))
	for i, e := range lhs {
		dst[i] = b.target(e, len(lhs) > 1)
	}
	if len(rhs) == 0 {
		for i, d := range dst {
			if d.mode != targetBlank && d.mode != targetCell {
				pc := b.pc()
				b.zero(pos, d.base, b.info.ObjectOf(lhs[i].(*ast.Ident)).Type())
				b.debugWrite(pc, lhs[i], d, d.base)
			}
		}
		return
	}
	first := b.f.Size
	var start engine.Reg
	if t, ok := ast.Unparen(rhs[0]).(*ast.TypeAssertExpr); ok && len(rhs) == 1 && len(dst) == 2 && dst[0].mode == targetBlank {
		start = b.emitAssertion(t, true)
	} else {
		start = b.values(pos, rhs, len(lhs))
	}
	for i, d := range dst {
		src := b.assigned(start, rhs, i, d.k)
		pc := b.pc()
		if d.localRecord() && len(rhs) == 1 && b.freshRecord(rhs[0], src) {
			b.emit(pos, vm.Move, d.base, src, 0)
		} else {
			b.write(pos, d, src)
		}
		b.debugWrite(pc, lhs[i], d, src)
		b.releaseSlice(pos, b.argumentType(rhs, i), first, start+engine.Reg(i))
	}
}

// A newly allocated slice result is a disposable header once transferred.
// Never clear an existing local or a value still needed by a suspended send.
func (b *emitter) releaseSlice(pos token.Pos, typ types.Type, first int, r engine.Reg) {
	if _, ok := typ.Underlying().(*types.Slice); int(r) >= first && ok {
		b.emit(pos, vm.Zero, r, 0, 0)
	}
}

func (b *emitter) modify(pos token.Pos, lhs ast.Expr, op token.Token, rhs ast.Expr) {
	dst := b.target(lhs, false)
	var y engine.Reg
	if rhs != nil {
		y = b.binaryRHS(pos, op, rhs)
	} else {
		y = b.constant(pos, constant.MakeInt64(1), dst.k)
	}
	dst = b.resolveTarget(dst)
	x := b.loadTarget(pos, dst)
	pc := b.pc()
	b.binary(pos, dst.k, op, x, x, y)
	b.storeTarget(pos, dst, x)
	b.debugWrite(pc, lhs, dst, x)
}
