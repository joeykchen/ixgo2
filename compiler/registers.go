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

// Integer blocks are interchangeable by length. Method windows can only
// share when all argument positions use the same storage representation.
type blockShape struct {
	n        int
	receiver *types.Var
	params   *types.Tuple
	boxed    bool
}

func (b *emitter) temporary(pos token.Pos, k engine.Kind) engine.Reg {
	var class regalloc.Class
	switch k.StorageKind() {
	case engine.Integer:
		class = regalloc.Integer
	case engine.Floating:
		class = regalloc.Float
	case engine.Boolean:
		class = regalloc.Bool
	default:
		return b.alloc(pos)
	}
	return b.temps.Slot(class, func() engine.Reg { return b.alloc(pos) })
}

// References tracked for release at statement boundaries must occupy
// newly allocated slots, even for instructions replacing a whole value.
func (b *emitter) scratch(pos token.Pos) engine.Reg {
	if b.fixed != nil {
		return b.alloc(pos)
	}
	return b.temps.Slot(regalloc.Whole, func() engine.Reg { return b.alloc(pos) })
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

func integerType(t types.Type) bool {
	u, ok := t.Underlying().(*types.Basic)
	return ok && u.Info()&types.IsInteger != 0
}

// A method's argument window starts with its receiver.
func (b *emitter) tupleBlock(pos token.Pos, tuple *types.Tuple, recv *types.Var) engine.Reg {
	n := tuple.Len()
	if recv != nil {
		n++
		if !integerType(recv.Type()) {
			if b.fixed != nil {
				return b.reserve(pos, n)
			}
			return b.tempBlock(pos, blockShape{n: n, receiver: recv, params: tuple})
		}
	}
	if n == 0 {
		return 0
	}
	if n == 1 && recv == nil {
		if x, ok := tuple.At(0).Type().Underlying().(*types.Basic); ok {
			switch x.Kind() {
			case types.Bool:
				return b.temporary(pos, engine.Boolean)
			case types.Float32, types.Float64:
				return b.temporary(pos, engine.Floating)
			}
		}
	}
	for v := range tuple.Variables() {
		if !integerType(v.Type()) {
			return b.reserve(pos, n)
		}
	}
	return b.integerBlock(pos, n)
}

// Boxed arguments change representation between evaluation and the call.
// Use a dedicated window for them and for mixed untyped assignments.
func (b *emitter) valueBlock(pos token.Pos, args []ast.Expr, params *types.Tuple) engine.Reg {
	n, integers, boxed := len(args), true, false
	for j, arg := range args {
		k := b.typeOf(arg)
		if params != nil && !k.IsInterface() && types.IsInterface(params.At(j).Type()) {
			boxed = true
		}
		integers = integers && k.IsInteger()
	}
	if integers && !boxed {
		return b.integerBlock(pos, n)
	}
	if params == nil || b.fixed != nil {
		return b.reserve(pos, n)
	}
	return b.tempBlock(pos, blockShape{n: n, params: params, boxed: boxed})
}

func (b *emitter) expr(e ast.Expr) engine.Reg {
	mark := b.temps.Mark()
	result := b.emitExpr(e, nil)
	b.debugExpr(e, result)
	b.temps.Keep(mark, result)
	return result
}

// Release only at a complete statement boundary. A whole loop or branch
// counts as one statement so a back edge cannot observe a cleared operand.
// Keep the ordinary code for functions containing unstructured jumps.
func (b *emitter) pointerDeaths(body *ast.BlockStmt) [][]types.Object {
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
				if ok && !obj.IsField() && isPointer(obj.Type()) {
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
		release = b.pointerDeaths(body)
	}
	if release == nil {
		b.stmt(body)
		return
	}
	b.fixed = make(map[engine.Reg]bool)
	var dead []engine.Reg
	for i, stmt := range body.List {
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
		for _, r := range dead {
			b.emit(stmt.End(), vm.Zero, r, 0, 0)
		}
		for r := first; r < b.f.Size; r++ {
			if !b.fixed[engine.Reg(r)] {
				b.emit(stmt.End(), vm.Zero, engine.Reg(r), 0, 0)
			}
		}
	}
}

// Methods and calls that collect a variadic tail need an argument window.
// A single multi-result call fills its own registers exactly once. Other
// arguments are evaluated in order, reusing their temporary registers.
func (b *emitter) callWindow(t *ast.CallExpr, params *types.Tuple, dst engine.Reg, pack bool) {
	pos := callPos(t)
	count := len(t.Args)
	arg := func(i int) engine.Reg { return b.expr(t.Args[i]) }
	if count == 1 {
		if tuple, ok := b.info.TypeOf(t.Args[0]).(*types.Tuple); ok {
			src := b.expr(t.Args[0])
			count = tuple.Len()
			arg = func(i int) engine.Reg { return src + engine.Reg(i) }
		}
	}
	fixed := params.Len()
	if pack {
		fixed--
	}
	mark := b.temps.Mark()
	if count == len(t.Args) {
		b.copyValues(dst, t.Args[:fixed], params)
	} else {
		for i := range fixed {
			b.move(pos, dst+engine.Reg(i), arg(i), b.kind(params.At(i).Type(), pos))
		}
		b.move(pos, dst, b.boxTuple(dst, t.Args, params), engine.AnyKind)
	}
	if !pack {
		return
	}
	last := dst + engine.Reg(fixed)
	if count == fixed {
		b.emit(pos, vm.Zero, last, 0, 0)
		return
	}
	tail := params.At(fixed).Type()
	ops := b.kind(tail, pos).Sequence()
	n := b.literal(pos, vm.Integer(count-fixed))
	b.makeSequence(pos, tail, ops, last, n, n)
	boxed := ops.Elem.IsInterface()
	for i := range count - fixed {
		value := arg(fixed + i)
		if boxed {
			value = b.boxArgument(t.Args, fixed+i, value)
		}
		b.emit(pos, ops.Set, last, b.literal(pos, vm.Integer(i)), value)
		b.temps.Restore(mark)
	}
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
