package compiler

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/regalloc"
	"github.com/joeykchen/ixgo2/internal/vm"
)

// Integer windows share by width. Short scalar windows can also
// share across declarations when every slot uses the same storage kind.
type blockShape struct {
	n        int
	receiver *types.Var
	params   *types.Tuple
	boxed    bool
	scalars  [3]uint8 // fits the padding after boxed on 32- and 64-bit hosts
}

func (b *emitter) pooledSlot(pos token.Pos, class regalloc.Class) engine.Reg {
	return b.temps.Slot(class, func() engine.Reg { return b.alloc(pos) })
}

func (b *emitter) temporary(pos token.Pos, k engine.Kind) engine.Reg {
	class, ok := scalarRegClass(k)
	if !ok {
		return b.alloc(pos)
	}
	return b.pooledSlot(pos, class)
}

func scalarRegClass(k engine.Kind) (regalloc.Class, bool) {
	switch k.StorageKind() {
	case engine.Integer:
		return regalloc.Integer, true
	case engine.Floating:
		return regalloc.Float, true
	case engine.Boolean:
		return regalloc.Bool, true
	}
	return 0, false
}

// References tracked for release at statement boundaries must occupy
// newly allocated slots, even for instructions replacing a whole value.
func (b *emitter) scratch(pos token.Pos) engine.Reg {
	if b.fixed != nil {
		return b.alloc(pos)
	}
	return b.pooledSlot(pos, regalloc.Whole)
}

// A method's argument window starts with its receiver.
func (b *emitter) tupleBlock(pos token.Pos, tuple *types.Tuple, recv *types.Var) engine.Reg {
	shape := blockShape{n: tuple.Len()}
	if recv != nil {
		shape.n++
		shape.receiver, shape.params = recv, tuple
	}
	return b.registerBlock(pos, shape, func(i int) (engine.Kind, bool) {
		if recv != nil {
			if i == 0 {
				return b.kind(recv.Type(), pos), false
			}
			i--
		}
		return b.kind(tuple.At(i).Type(), pos), false
	})
}

func (b *emitter) valueBlock(pos token.Pos, args []ast.Expr, params *types.Tuple) engine.Reg {
	shape := blockShape{n: len(args), params: params}
	return b.registerBlock(pos, shape, func(i int) (engine.Kind, bool) {
		k := b.typeOf(args[i])
		return k, params != nil && !k.IsInterface() && types.IsInterface(params.At(i).Type())
	})
}

// Arguments, results and parallel assignments can reuse the same window
// when every register has the same storage kind. Keep a dedicated window
// for arguments that change representation during interface boxing.
func (b *emitter) registerBlock(pos token.Pos, fallback blockShape, operand func(int) (engine.Kind, bool)) engine.Reg {
	n := fallback.n
	if n == 0 {
		return 0
	}
	shape := blockShape{n: n}
	integers, scalar := true, n <= len(shape.scalars)
	for i := range n {
		k, boxed := operand(i)
		k = k.StorageKind()
		if n == 1 && (fallback.receiver == nil || k == engine.Integer) {
			return b.temporary(pos, k)
		}
		fallback.boxed = fallback.boxed || boxed
		integers = integers && k == engine.Integer
		scalar = scalar && k.IsScalar()
		if scalar {
			shape.scalars[i] = uint8(k)
		}
	}
	switch {
	case integers && !fallback.boxed:
		shape = blockShape{n: n}
	case b.fixed != nil:
		return b.reserve(pos, n)
	case !scalar || fallback.boxed:
		if fallback.receiver == nil && fallback.params == nil {
			return b.reserve(pos, n)
		}
		shape = fallback
	}
	return b.temps.Window(shape, func() engine.Reg { return b.reserve(pos, n) })
}

func (b *emitter) expr(e ast.Expr) engine.Reg {
	mark := b.temps.Mark()
	result := b.emitExpr(e, nil)
	b.debugExpr(e, result)
	b.temps.Keep(mark, result)
	return result
}

// A slice of a nested array may not retain the enclosing cell observed
// by a weak pointer or a cleanup. Direct arrays share their backing.
func hasNestedArray(typ types.Type) bool {
	nested := func(t types.Type) bool {
		_, array := t.Underlying().(*types.Array)
		return array || hasNestedArray(t)
	}
	switch t := typ.Underlying().(type) {
	case *types.Array:
		return nested(t.Elem())
	case *types.Struct:
		for f := range t.Fields() {
			if nested(f.Type()) {
				return true
			}
		}
	}
	return false
}

// Release only at a complete statement boundary. A whole loop or branch
// counts as one statement so a back edge cannot observe a cleared operand.
// Keep the ordinary code for functions containing unstructured jumps.
func (b *emitter) referenceDeaths(body *ast.BlockStmt) [][]types.Object {
	last := make(map[types.Object]int)
	for i, stmt := range body.List {
		for n := range ast.Preorder(stmt) {
			switch t := n.(type) {
			case *ast.BranchStmt:
				if t.Tok == token.GOTO {
					return nil
				}
			case *ast.Ident:
				obj, ok := b.info.ObjectOf(t).(*types.Var)
				if !ok || obj.IsField() {
					continue
				}
				if t, basic := obj.Type().Underlying().(*types.Basic); !basic || t.Kind() == types.UnsafePointer {
					last[obj] = i
				}
			}
		}
	}
	for result := range b.results.Variables() {
		delete(last, result)
	}
	release := make([][]types.Object, len(body.List))
	for obj, i := range last {
		if b.captured[obj] && hasNestedArray(obj.Type()) {
			continue
		}
		release[i] = append(release[i], obj)
	}
	return release
}

// Weak pointers and finalizers can observe explicit drops. Constants and local
// variables have stable registers. All other slots allocated inside one
// outer statement are scratch space once that statement completes.
func (b *emitter) compileStatements(body *ast.BlockStmt) {
	var release [][]types.Object
	if b.p.Finalizers || b.weakPointers {
		release = b.referenceDeaths(body)
	}
	if release == nil {
		b.stmt(body)
		return
	}
	b.fixed = make(map[engine.Reg]bool)
	var dead []engine.Reg
	for i, stmt := range body.List {
		b.ptrTemps = b.ptrTemps[:0]
		first, lits := b.f.Size, len(b.f.Literals)
		b.stmt(stmt)
		if _, ret := stmt.(*ast.ReturnStmt); ret {
			continue
		}
		for _, lit := range b.f.Literals[lits:] {
			b.fixed[lit.Index] = true
		}
		dead = dead[:0]
		// Zero drops this frame's reference, never the contents of
		// a cell that another closure might still need.
		for _, obj := range release[i] {
			if r, ok := b.locals[obj]; ok {
				dead = append(dead, r)
			}
		}
		slices.Sort(dead)
		for r := first; r < b.f.Size; r++ {
			if !b.fixed[engine.Reg(r)] {
				dead = append(dead, engine.Reg(r))
			}
		}
		end := endPos(stmt)
		for _, r := range dead {
			b.emit(end, vm.Zero, r, engine.DropAfterCall, 0)
		}
	}
}

// Ordinary calls can reuse the expression registers. Only methods and
// packed variadics need space for a receiver or a constructed slice.
func (b *emitter) callWindow(t *ast.CallExpr, params *types.Tuple, recv *types.Var, pack bool) engine.Reg {
	pos := callPos(t)
	if recv == nil && !pack {
		return b.arguments(pos, t.Args, params)
	}
	start := b.tupleBlock(pos, params, recv)
	dst := start
	if recv != nil {
		b.method(t.Fun, start)
		dst++
	}
	fixed := params.Len()
	if pack {
		fixed--
	}
	count := len(t.Args)
	tuple, src, expanded := b.tupleArgs(t.Args)
	if !expanded {
		b.copyValues(dst, t.Args[:fixed], params)
	} else {
		count = tuple.Len()
		for i := range fixed {
			b.move(pos, dst+engine.Reg(i), src+engine.Reg(i), b.kind(params.At(i).Type(), pos))
		}
		b.move(pos, dst, b.boxTuple(dst, t.Args, params), engine.AnyKind)
	}
	if !pack {
		return start
	}
	last := dst + engine.Reg(fixed)
	if count == fixed {
		b.zeroRegister(pos, last)
		return start
	}
	mark := b.temps.Mark()
	tail := params.At(fixed).Type()
	ops := b.kind(tail, pos).Sequence()
	n := b.literal(pos, vm.Integer(count-fixed))
	b.makeSequence(pos, tail, ops, last, n, n)
	boxed := ops.Elem.IsInterface()
	for i := range count - fixed {
		value := src + engine.Reg(fixed+i)
		if !expanded {
			value = b.expr(t.Args[fixed+i])
		}
		if boxed {
			value = b.boxArgument(t.Args, fixed+i, value)
		}
		b.emit(pos, ops.Set, last, b.literal(pos, vm.Integer(i)), value)
		b.temps.Restore(mark)
	}
	return start
}

func (b *emitter) addParam(pos token.Pos, typ types.Type) engine.Reg {
	k := b.kind(typ, pos)
	index := len(b.f.Params)
	b.f.Params = append(b.f.Params, k)
	switch k {
	case engine.Callable:
		sig := typ.Underlying().(*types.Signature)
		id := b.typeID(sig)
		b.registerCallback(sig, id)
		b.f.BindInput(index, engine.ParamBinding{Callback: id})
	case engine.PointerKind:
		if elem := hostPointerElem(typ); elem != engine.Void {
			b.f.BindInput(index, engine.ParamBinding{Pointer: elem})
		}
	case engine.InterfaceKind:
		if stream := streamInterface(typ.Underlying().(*types.Interface)); stream != nil {
			b.f.BindInput(index, engine.ParamBinding{Stream: stream})
		}
	}
	return b.alloc(pos)
}
