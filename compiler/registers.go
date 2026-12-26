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

// Integer windows share by width. Short scalar argument lists can also
// share across declarations when every slot uses the same storage kind.
type blockShape struct {
	n        int
	receiver *types.Var
	params   *types.Tuple
	boxed    bool
	scalars  [3]uint8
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

func (b *emitter) integerBlock(pos token.Pos, n int) engine.Reg {
	if n == 1 {
		return b.temporary(pos, engine.Integer)
	}
	return b.tempBlock(pos, blockShape{n: n})
}

func (b *emitter) tempBlock(pos token.Pos, shape blockShape) engine.Reg {
	return b.temps.Window(shape, func() engine.Reg { return b.reserve(pos, shape.n) })
}

func (b *emitter) windowBlock(pos token.Pos, shape blockShape) engine.Reg {
	if b.fixed != nil {
		return b.reserve(pos, shape.n)
	}
	return b.tempBlock(pos, shape)
}

func scalarStorageKind(t types.Type) engine.Kind {
	u, ok := t.Underlying().(*types.Basic)
	if !ok {
		return engine.Void
	}
	switch k := basicKinds[u.Kind()]; {
	case k.IsInteger():
		return engine.Integer
	case k.IsFloat():
		return engine.Floating
	case k == engine.Boolean:
		return engine.Boolean
	default:
		return engine.Void
	}
}

func integerType(t types.Type) bool {
	return scalarStorageKind(t) == engine.Integer
}

func integerTuple(tuple *types.Tuple) bool {
	for v := range tuple.Variables() {
		if !integerType(v.Type()) {
			return false
		}
	}
	return true
}

func (b *emitter) classifyValues(args []ast.Expr, params *types.Tuple) (integers bool, shape blockShape) {
	integers = true
	shape.n = len(args)
	small := shape.n <= len(shape.scalars)
	for j, arg := range args {
		k := b.typeOf(arg)
		if params != nil && !k.IsInterface() && types.IsInterface(params.At(j).Type()) {
			shape.boxed = true
		}
		integers = integers && k.IsInteger()
		if small && k.IsScalar() {
			shape.scalars[j] = uint8(k.StorageKind())
		} else {
			small = false
		}
	}
	if !small || shape.boxed {
		shape = blockShape{n: len(args), params: params, boxed: shape.boxed}
	}
	return integers, shape
}

// A method's argument window starts with its receiver.
func (b *emitter) tupleBlock(pos token.Pos, tuple *types.Tuple, recv *types.Var) engine.Reg {
	n := tuple.Len()
	if recv != nil {
		n++
		if !integerType(recv.Type()) {
			return b.windowBlock(pos, blockShape{n: n, receiver: recv, params: tuple})
		}
	}
	if n == 0 {
		return 0
	}
	if n == 1 && recv == nil {
		return b.temporary(pos, scalarStorageKind(tuple.At(0).Type()))
	}
	if !integerTuple(tuple) {
		return b.reserve(pos, n)
	}
	return b.integerBlock(pos, n)
}

// Boxed arguments change representation between evaluation and the call.
// Use a dedicated window for them and for mixed untyped assignments.
func (b *emitter) valueBlock(pos token.Pos, args []ast.Expr, params *types.Tuple) engine.Reg {
	n := len(args)
	integers, shape := b.classifyValues(args, params)
	if integers && !shape.boxed {
		return b.integerBlock(pos, n)
	}
	if params == nil {
		return b.reserve(pos, n)
	}
	return b.windowBlock(pos, shape)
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
		b.emit(pos, vm.Zero, last, 0, 0)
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
		if ptr := b.hostPointerType(typ); ptr != nil {
			b.f.BindInput(index, engine.ParamBinding{Pointer: ptr})
		}
	case engine.InterfaceKind:
		if stream := streamInterface(typ.Underlying().(*types.Interface)); stream != nil {
			b.f.BindInput(index, engine.ParamBinding{Stream: stream})
		}
	}
	return b.alloc(pos)
}
