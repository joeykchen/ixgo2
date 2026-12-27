package compiler

import (
	"go/ast"
	"go/token"
	"go/types"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/regalloc"
)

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

func selectedField(typ types.Type, index int) (types.Type, bool) {
	u := typ.Underlying()
	ptr, indirect := pointerType(typ)
	if indirect {
		u = ptr.Elem().Underlying()
	}
	return u.(*types.Struct).Field(index).Type(), indirect
}

// Only record fields need a separate destination. Scalar and reference fields
// can use the reserved output register directly.
func (b *emitter) fieldNeedsCopy(typ types.Type, pos token.Pos) bool {
	if _, ok := typ.Underlying().(*types.Struct); !ok {
		return false
	}
	return b.kind(typ, pos) == engine.Structure
}

// The final index names a field or method on the selected owner.
// An embedded pointer starts a new owner, even in an unaddressable
// value such as makeOuter().Inner.Method(). Read through the last pointer,
// then take addresses only along the remaining path.
func (b *emitter) selectionOwner(pos token.Pos, root selectionRoot, path []int, address bool) (engine.Reg, types.Type) {
	path = path[:len(path)-1]
	if !address {
		return b.readPath(pos, root, path, nil)
	}
	typ, prefix := root.typ, 0
	for i, index := range path {
		typ, _ = selectedField(typ, index)
		if isPointer(typ) {
			prefix = i + 1
		}
	}
	src := root.src
	if prefix > 0 {
		src, _ = b.readPath(pos, root, path[:prefix], nil)
	} else if root.expr != nil {
		src = b.targetOwner(root.expr, root.dst)
	}
	for _, index := range path[prefix:] {
		field := engine.Reg(index + 1)
		if dst := root.dst; dst != nil {
			dst.owner = &target{mode: targetIndirect, pos: pos, owner: dst.owner, base: src, index: field}
		} else {
			src = b.fieldAddress(pos, src, field)
		}
	}
	return src, typ
}

func (b *emitter) readPath(pos token.Pos, root selectionRoot, path []int, out *engine.Reg) (engine.Reg, types.Type) {
	typ, src := root.typ, root.src
	if root.expr != nil {
		src = b.expr(root.expr)
	}
	for i, index := range path {
		next, indirect := selectedField(typ, index)
		var dst engine.Reg
		switch {
		case out != nil && i == len(path)-1 && !b.fieldNeedsCopy(next, pos):
			dst = *out
		case indirect:
			dst = b.scratch(pos)
		default:
			dst = b.alloc(pos)
		}
		op, field := engine.OpGetField, engine.Reg(index)
		if indirect {
			op, field = engine.OpReadRef, field+1
		}
		b.fieldOp(pos, dst, src, field, op)
		typ, src = next, dst
	}
	return src, typ
}

func (b *emitter) fieldTarget(s *ast.SelectorExpr, dst *target) (engine.Reg, engine.Reg) {
	path := b.fieldPath(s)
	root := b.root(s.X)
	root.dst = dst
	owner, _ := b.selectionOwner(s.Pos(), root, path, true)
	return owner, engine.Reg(path[len(path)-1] + 1)
}

func (b *emitter) fieldAddress(pos token.Pos, owner, index engine.Reg) engine.Reg {
	return b.fieldOp(pos, b.scratch(pos), owner, index, engine.OpFieldAddr)
}

func (b *emitter) fieldOp(pos token.Pos, dst, src, index engine.Reg, op engine.Opcode) engine.Reg {
	b.emit(pos, op, dst, src, index)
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
	return b.copyValueInto(e.Pos(), b.scratch(e.Pos()), src, engine.PointerKind)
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
	switch e.(type) {
	case *ast.IndexExpr, *ast.SelectorExpr:
		return b.addressOf(e)
	}
	id, ok := e.(*ast.Ident)
	if !ok {
		b.fail(e.Pos(), "pointer receiver requires a variable")
	}
	dst := b.target(id, false)
	if dst.mode == targetCell {
		return dst.base
	}
	addr := b.alloc(e.Pos())
	op := engine.OpLocalAddr
	if dst.mode == targetGlobal {
		op = engine.OpGlobalAddr
	}
	b.emit(e.Pos(), op, addr, dst.base, 0)
	return addr
}

func (b *emitter) readRef(pos token.Pos, addr, field engine.Reg) engine.Reg {
	return b.fieldOp(pos, b.scratch(pos), addr, field, engine.OpReadRef)
}

func (b *emitter) method(e ast.Expr, dst engine.Reg) {
	defer b.temps.Restore(b.temps.Mark())
	s, sel := b.selectorSelection(e)
	if sel == nil || sel.Kind() != types.MethodVal {
		b.fail(e.Pos(), "unsupported method expression")
	}
	b.receiver(e.Pos(), sel, b.root(s.X), dst)
}

func (b *emitter) checkReceiver(pos token.Pos, src engine.Reg) {
	b.emit(pos, engine.OpCheckReceiver, src, 0, 0)
}

func (b *emitter) receiver(pos token.Pos, sel *types.Selection, root selectionRoot, dst engine.Reg) {
	typ := sel.Obj().Type().(*types.Signature).Recv().Type()
	first := b.pc()
	ptr, indirect := typ.Underlying().(*types.Pointer)
	src, actual := b.selectionOwner(pos, root, sel.Index(), indirect)
	if indirect {
		// (*p).M takes &*p when M needs a pointer receiver. Check that
		// address at selection time, but allow a nil p.M or embedded pointer.
		if star, ok := ast.Unparen(root.expr).(*ast.StarExpr); ok && len(sel.Index()) == 1 && !isPointer(root.typ) {
			b.checkReceiver(star.Star, src)
		}
		if _, array := ptr.Elem().Underlying().(*types.Array); array {
			src = b.arrayData(pos, src, 0, engine.OpArrayAddr)
		}
	} else if isPointer(actual) {
		src = b.readRef(pos, src, 0)
	}
	b.placeOperand(pos, first, dst, src, b.kind(typ, pos))
}
