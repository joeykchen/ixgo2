package compiler

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/vm"
)

type control struct {
	parent            *control
	loop, falls       bool
	label             string
	breaks, continues []int
}

func (b *emitter) begin(loop bool, label string) {
	b.flow = &control{parent: b.flow, loop: loop, label: label}
}
func (b *emitter) patchAll(branches []int) {
	for _, pc := range branches {
		b.patch(pc)
	}
}
func (b *emitter) end() {
	b.patchAll(b.flow.breaks)
	b.flow = b.flow.parent
}

// branch returns jumps taken when the expression matches when. A
// short-circuit jump in the other direction skips the remaining operand.
func (b *emitter) branch(e ast.Expr, when bool) []int {
	switch n := ast.Unparen(e).(type) {
	case *ast.UnaryExpr:
		if n.Op == token.NOT {
			return b.branch(n.X, !when)
		}
	case *ast.BinaryExpr:
		if n.Op == token.LAND || n.Op == token.LOR {
			short := n.Op == token.LOR
			first := b.branch(n.X, short)
			last := b.branch(n.Y, when)
			if short == when {
				return append(first, last...)
			}
			b.patchAll(first)
			return last
		}
	}
	return []int{b.emitCondition(e, when)}
}

func (b *emitter) emitCondition(e ast.Expr, when bool) int {
	if t, ok := ast.Unparen(e).(*ast.BinaryExpr); ok && t.Op.Precedence() == token.EQL.Precedence() && b.info.Types[t].Value == nil {
		if branch, ok := b.comparisonBranch(t.X, t.Y, t.Op); ok {
			op := branch.no
			if when {
				op = branch.yes
			}
			x := b.expr(t.X)
			if branch.swap {
				return b.emit(t.OpPos, op, 0, b.expr(t.Y), x)
			}
			if vm.JumpIEq <= op && op <= vm.JumpIGe {
				if n, ok := b.intImmediate(t.Y); ok {
					return b.emit(t.OpPos, vm.JumpIEqImm+(op-vm.JumpIEq), 0, x, n)
				}
			}
			return b.emit(t.OpPos, op, 0, x, b.expr(t.Y))
		}
	}
	op := vm.False
	if when {
		op = vm.True
	}
	return b.emit(e.Pos(), op, 0, b.expr(e), 0)
}

func (b *emitter) intImmediate(e ast.Expr) (engine.Reg, bool) {
	if v := b.info.Types[e].Value; v != nil {
		n := b.constantSlot(e.Pos(), v, b.typeOf(e)).I
		return engine.Reg(n), fitsImmediate(n)
	}
	return 0, false
}

// A narrow operand is already rounded or truncated in its register. Only
// unsigned machine-word ordering needs a separate comparison instruction.
func (b *emitter) comparisonBranch(left, right ast.Expr, op token.Token) (branchPair, bool) {
	k := b.typeOf(left)
	if k.WideUnsigned() && op != token.EQL && op != token.NEQ {
		return branchPair{}, false
	}
	branch, ok := branches[binaryOps[k.StorageKind()][op]]
	return branch, ok && !types.IsInterface(b.info.TypeOf(right))
}

func (b *emitter) stmt(s ast.Stmt) {
	if s == nil {
		return
	}
	mark := b.temps.Mark()
	defer b.temps.Restore(mark)
	var label string
	for {
		l, ok := s.(*ast.LabeledStmt)
		if !ok {
			break
		}
		label = l.Label.Name
		if b.labels == nil {
			b.labels = make(map[string]engine.Reg)
		}
		b.labels[label] = b.pc()
		s = l.Stmt
	}
	pos := s.Pos()
	switch t := s.(type) {
	case *ast.EmptyStmt:
	case *ast.BlockStmt:
		for _, item := range t.List {
			b.stmt(item)
		}
	case *ast.ExprStmt:
		b.expr(t.X)
	case *ast.SendStmt:
		first := b.f.Size
		value, ch, elem := b.sendOperands(t, b.expr)
		b.emit(pos, engine.OpChanSend, value, ch, elem)
		b.releaseSlice(pos, b.info.TypeOf(t.Value), first, value)
	case *ast.DeclStmt:
		decl := t.Decl.(*ast.GenDecl)
		if decl.Tok != token.VAR {
			return
		}
		for _, spec := range decl.Specs {
			v := spec.(*ast.ValueSpec)
			if b.prefixArrays[b.info.Defs[v.Names[0]]] {
				continue
			}
			var lhs []ast.Expr
			for _, id := range v.Names {
				lhs = append(lhs, id)
			}
			b.assign(v.Pos(), lhs, v.Values)
			b.temps.Restore(mark)
		}
	case *ast.AssignStmt:
		if t.Tok == token.ASSIGN || t.Tok == token.DEFINE {
			b.assign(pos, t.Lhs, t.Rhs)
			return
		}
		b.modify(pos, t.Lhs[0], token.ADD+t.Tok-token.ADD_ASSIGN, t.Rhs[0])
	case *ast.IncDecStmt:
		op := token.ADD
		if t.Tok == token.DEC {
			op = token.SUB
		}
		b.modify(pos, t.X, op, nil)
	case *ast.IfStmt:
		b.stmt(t.Init)
		skip := b.branch(t.Cond, false)
		b.stmt(t.Body)
		if t.Else != nil {
			end := b.emit(pos, vm.Jump, 0, 0, 0)
			b.patchAll(skip)
			b.stmt(t.Else)
			b.patch(end)
		} else {
			b.patchAll(skip)
		}
	case *ast.ForStmt:
		b.stmt(t.Init)
		b.begin(true, label)
		start := b.pc()
		if t.Cond != nil {
			b.flow.breaks = b.branch(t.Cond, false)
		}
		body := b.pc()
		b.stmt(t.Body)
		b.patchAll(b.flow.continues)
		if !b.sharedLoopVars(t.Pos()) {
			b.nextIteration(t.Init)
		}
		if !b.countedLoop(start, body, t.Post) {
			b.stmt(t.Post)
			b.emit(pos, vm.Jump, start, 0, 0)
		}
		b.end()
	case *ast.SelectStmt:
		b.selectStmt(t, label)
	case *ast.RangeStmt:
		b.rangeStmt(t, label)
	case *ast.SwitchStmt:
		b.stmt(t.Init)
		b.switchStmt(t.Tag, t.Body, label, false)
	case *ast.TypeSwitchStmt:
		b.stmt(t.Init)
		var guard ast.Expr
		if a, ok := t.Assign.(*ast.AssignStmt); ok {
			guard = a.Rhs[0]
		} else {
			guard = t.Assign.(*ast.ExprStmt).X
		}
		b.switchStmt(ast.Unparen(guard).(*ast.TypeAssertExpr).X, t.Body, label, true)
	case *ast.BranchStmt:
		b.branchStmt(t)
	case *ast.DeferStmt:
		b.call(t.Call, engine.OpDefer)
	case *ast.GoStmt:
		b.call(t.Call, engine.OpGo)
	case *ast.ReturnStmt:
		b.returnStmt(t)
	default:
		b.fail(pos, "unsupported statement %T", s)
	}
}

func (b *emitter) hasResultSlots() bool {
	return len(b.f.Results) != 0 && (b.results.At(0).Name() != "" || b.captured[b.results.At(0)])
}

func (b *emitter) returnStmt(t *ast.ReturnStmt) {
	pos := t.Pos()
	owner := b.sourceFunction()
	stored := owner.hasResultSlots()
	var result engine.Reg
	if len(t.Results) != 0 {
		result = b.values(pos, t.Results, len(owner.f.Results))
		result = b.boxTuple(result, t.Results, owner.results)
		if stored {
			for i, k := range owner.f.Results {
				obj := owner.results.At(i)
				b.write(pos, target{base: b.local(obj), cell: b.captured[obj], k: k}, result+engine.Reg(i))
			}
		}
	}
	if b != owner {
		// Evaluate once in the loop, then replay only a bare return after
		// each enclosing iterator has stopped and run its own defers.
		b.rangeExit(&ast.ReturnStmt{Return: pos})
		return
	}
	if !stored && len(b.f.Results) == 1 {
		k := b.f.Results[0]
		if b.hasDefer || k == engine.Structure && !b.freshRecord(t.Results[0], result) {
			result = b.freeze(pos, result, k)
		}
	}
	b.drain(pos)
	if stored {
		result = b.loadResults(pos)
	}
	b.emit(pos, engine.OpReturn, result, 0, 0)
}

func (b *emitter) loadResults(pos token.Pos) engine.Reg {
	result := b.reserve(pos, len(b.f.Results))
	for i, k := range b.f.Results {
		b.move(pos, result+engine.Reg(i), b.readLocal(pos, b.results.At(i)), k)
	}
	return result
}

func (b *emitter) sharedLoopVars(pos token.Pos) bool {
	return b.oldLoops != nil && b.oldLoops[b.p.Files.File(pos)]
}

func (b *emitter) rangeStmt(t *ast.RangeStmt, label string) {
	if t.Tok == token.DEFINE && b.sharedLoopVars(t.Pos()) {
		for _, e := range [2]ast.Expr{t.Key, t.Value} {
			if id, ok := e.(*ast.Ident); ok && b.captured[b.info.Defs[id]] {
				b.identTarget(id, true) // One cell per loop entry, before the back edge.
			}
		}
	}
	switch typ := b.info.TypeOf(t.X).Underlying().(type) {
	case *types.Map:
		b.rangeMap(t, typ, label)
		return
	case *types.Chan:
		b.rangeChannel(t, typ, label)
		return
	case *types.Signature:
		b.rangeFunc(t, typ, label)
		return
	}
	pos := t.Pos()
	k := b.typeOf(t.X)
	pointer := k == engine.PointerKind
	if pointer {
		k = b.arrayBehind(t.X)
	}
	if !k.IsSlice() && !k.IsInteger() && !k.IsArray() && k != engine.Text {
		b.fail(pos, "range requires an integer, slice, array or string")
	}
	value := t.Value
	if id, ok := value.(*ast.Ident); ok && id.Name == "_" {
		value = nil
	}
	var seq, n engine.Reg
	check, next := vm.JumpIGe, vm.Next
	if k.IsInteger() && !k.WideUnsigned() {
		if imm, ok := b.intImmediate(t.X); ok {
			n, check, next = imm, vm.JumpIGeImm, vm.NextImm
		} else {
			n = b.snapshot(t.X)
		}
	} else if k.IsArray() {
		if value != nil || !b.constantArrayLen(t.X) {
			seq = b.snapshot(t.X)
		}
		n = b.literal(pos, vm.Integer(k.ArrayLen()))
	} else {
		seq = b.snapshot(t.X)
		n = seq
		if !k.IsInteger() {
			n = b.alloc(pos)
			b.emit(pos, k.Sequence().Length, n, seq, 0)
		}
	}
	idx := b.alloc(pos)
	if k == engine.Text {
		b.alloc(pos) // idx+1 holds the decoded rune width across the body
	}
	b.emit(pos, vm.Zero, idx, 0, 0)
	b.begin(true, label)
	start := b.pc()
	if k.WideUnsigned() {
		test := b.alloc(pos)
		b.emit(pos, engine.OpULt, test, idx, n)
		b.flow.breaks = []int{b.emit(pos, vm.False, 0, test, 0)}
	} else {
		b.flow.breaks = []int{b.emit(pos, check, 0, idx, n)}
	}
	var elem engine.Reg
	if k == engine.Text {
		elem = b.alloc(pos)
		b.emit(pos, engine.OpDecodeRune, elem, seq, idx)
	} else if value != nil {
		// Both assignments can alias the element. Save it before writing the key.
		elem = b.alloc(pos)
		source := seq
		if pointer {
			source = b.arrayData(pos, seq, 0, engine.OpArrayRead)
		}
		b.emit(pos, k.Sequence().Get, elem, source, idx)
	}
	var keyType, elemType types.Type = types.Typ[types.Int], types.Typ[types.Int]
	switch {
	case k.IsInteger():
		keyType = b.info.TypeOf(t.X)
	case k == engine.Text:
		elemType = types.Typ[types.Rune]
	case k.IsArray():
		typ := b.info.TypeOf(t.X)
		if pointer {
			typ = typ.Underlying().(*types.Pointer).Elem()
		}
		elemType = typ.Underlying().(*types.Array).Elem()
	case k.IsSlice():
		elemType = b.info.TypeOf(t.X).Underlying().(*types.Slice).Elem()
	}
	b.rangeValues(t, idx, elem, keyType, elemType)
	b.stmt(t.Body)
	b.patchAll(b.flow.continues)
	if k == engine.Text || k.WideUnsigned() {
		step := idx + 1
		if k != engine.Text {
			step = b.literal(pos, vm.Integer(1))
		}
		b.emit(pos, vm.IAdd, idx, idx, step)
		b.emit(pos, vm.Jump, start, 0, 0)
	} else {
		b.emit(pos, next, start+1, idx, n)
	}
	b.end()
}

func (b *emitter) switchCase(tag, e ast.Expr, src engine.Reg) int {
	y := b.expr(e)
	if branch, ok := b.comparisonBranch(tag, e, token.EQL); ok {
		return b.emit(e.Pos(), branch.yes, 0, src, y)
	}
	test := b.temporary(e.Pos(), engine.Boolean)
	b.equal(e.Pos(), token.EQL, test, tag, e, src, y)
	return b.emit(e.Pos(), vm.True, 0, test, 0)
}

// Emit all tests first, so fallthrough reaches the next body without
// evaluating its case expressions. The guard is evaluated exactly once.
func (b *emitter) switchStmt(tag ast.Expr, body *ast.BlockStmt, label string, typed bool) {
	b.begin(false, label)
	var src, pair engine.Reg
	if tag != nil {
		src = b.snapshot(tag)
	}
	if typed {
		pair = b.reserve(body.Pos(), 2)
	}
	matches := make([][]int, len(body.List))
	mark := b.temps.Mark()
	for i, s := range body.List {
		clause := s.(*ast.CaseClause)
		for _, e := range clause.List {
			pos := e.Pos()
			switch {
			case tag == nil && b.typeOf(e).IsInterface():
				// The implicit tag is true. Compare its boxed value with
				// the dynamic value of the case, including its type.
				y := b.expr(e)
				test := b.temporary(pos, engine.Boolean)
				tagValue := b.boxConstant(pos, types.Typ[types.Bool], constant.MakeBool(true))
				b.emit(pos, engine.OpInterfaceEqual, test, tagValue, y)
				matches[i] = append(matches[i], b.emit(pos, vm.True, 0, test, 0))
			case tag == nil:
				matches[i] = append(matches[i], b.branch(e, true)...)
			case typed:
				if b.info.Types[e].IsNil() {
					b.emit(pos, engine.OpNilRef, pair+1, src, 0)
				} else {
					// Only a bound, single-type case needs the narrowed value.
					discard := len(clause.List) != 1 || b.info.Implicits[clause] == nil
					site := b.assertionSite(s.Pos(), tag, e, discard)
					b.emit(s.Pos(), engine.OpAssertOK, pair, src, site)
				}
				matches[i] = append(matches[i], b.emit(pos, vm.True, 0, pair+1, 0))
			default:
				matches[i] = append(matches[i], b.switchCase(tag, e, src))
			}
			b.temps.Restore(mark)
		}
	}
	fallback := b.emit(body.Pos(), vm.Jump, 0, 0, 0)
	for i, s := range body.List {
		clause := s.(*ast.CaseClause)
		if clause.List == nil {
			b.patch(fallback)
			fallback = -1
		}
		b.patchAll(matches[i])
		if obj := b.info.Implicits[clause]; obj != nil {
			// A single non-nil type narrows the guard. All other cases
			// bind a copy of the original interface, including default.
			value := src
			if len(clause.List) == 1 && !b.info.Types[clause.List[0]].IsNil() {
				value = pair
			}
			dst := b.local(obj)
			if b.captured[obj] {
				b.emit(clause.Pos(), engine.OpBox, dst, value, 0)
			} else {
				b.move(clause.Pos(), dst, value, b.kind(obj.Type(), obj.Pos()))
			}
		}
		b.flow.falls = false
		for _, stmt := range clause.Body {
			b.stmt(stmt)
		}
		if !b.flow.falls && i+1 < len(body.List) {
			b.flow.breaks = append(b.flow.breaks, b.emit(clause.Pos(), vm.Jump, 0, 0, 0))
		}
	}
	if fallback >= 0 {
		b.patch(fallback)
	}
	b.end()
}

type target struct {
	owner                                            *target
	pos                                              token.Pos
	unsigned                                         bool
	arrayIndex                                       engine.Reg
	global, indexed, blank, mapIndex, cell, indirect bool
	base, index                                      engine.Reg
	k                                                engine.Kind
	seq                                              engine.Kind
}

// Shared locations retain their normal assignment and storage semantics.
func (d target) localRecord() bool {
	return d.k == engine.Structure && !d.global && !d.cell && !d.indexed && !d.indirect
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
		return target{blank: true}
	}
	obj := b.info.ObjectOf(t)
	if h := b.hosts[obj]; h.address != nil {
		return target{indirect: true, base: b.hostAddress(t.Pos(), h), k: b.kind(obj.Type(), t.Pos())}
	}
	index, global := b.globals[obj]
	if !global {
		index = b.local(obj)
	}
	if b.captured[obj] && declare {
		b.zero(t.Pos(), index, obj.Type())
		b.emit(t.Pos(), engine.OpBox, index, index, 0)
	}
	return target{global: global, cell: b.captured[obj], base: index, k: b.kind(obj.Type(), t.Pos())}
}

func (b *emitter) target(e ast.Expr, freeze bool) target {
	switch t := b.variableExpr(e).(type) {
	case *ast.Ident:
		return b.identTarget(t, b.info.Defs[t] != nil)
	case *ast.StarExpr:
		return target{indirect: true, base: b.snapshot(t.X), k: b.typeOf(t)}
	case *ast.SelectorExpr:
		dst := target{pos: e.Pos(), indirect: true, k: b.typeOf(t)}
		dst.base, dst.index = b.fieldTarget(t, &dst)
		return dst
	case *ast.IndexExpr:
		eval := b.expr
		if freeze {
			eval = b.snapshot
		}
		seq := b.typeOf(t.X)
		if seq == engine.PointerKind {
			seq = b.arrayBehind(t.X)
		}
		// Bounds checks may run after other writes. Keep each bracket's position.
		dst := target{pos: t.Lbrack, seq: seq, mapIndex: seq.IsMap()}
		dst.unsigned = !dst.mapIndex && b.unsignedBound(t.Index)
		if seq.IsArray() {
			// Array assignment targets the variable, even if an earlier
			// assignment in this statement replaces its current value.
			dst.indirect, dst.k = true, seq.ArrayElem()
			dst.base, dst.index = b.arrayOwner(t.X, &dst)
			dst.arrayIndex = eval(t.Index)
			return dst
		}
		dst.base, dst.index = b.indexOperands(t, freeze)
		dst.indexed, dst.k = true, b.typeOf(t)
		return dst
	}
	b.fail(e.Pos(), "unsupported assignment target")
	return target{}
}

// Evaluate slice headers, indices and pointer operands once. Taking the
// address of an element or nested field can itself panic, so emit that part
// only at the corresponding write, after the RHS and earlier assignments.
func (b *emitter) targetOwner(e ast.Expr, dst *target) engine.Reg {
	if dst != nil && !isPointer(b.info.TypeOf(e)) {
		switch b.variableExpr(e).(type) {
		case *ast.IndexExpr, *ast.SelectorExpr:
			parent := b.target(e, true)
			dst.owner = &parent
			return 0
		}
	}
	return b.address(e)
}

// A compound assignment resolves its target once, before reading it.
func (b *emitter) resolveTarget(dst *target) {
	if p := dst.owner; p != nil {
		b.resolveTarget(p)
		switch {
		case p.seq.IsArray():
			a := b.arrayData(p.pos, p.base, p.index, engine.OpArrayView)
			dst.base = b.elementAddress(p.pos, p.seq, a, p.arrayIndex)
		case p.indexed:
			dst.base = b.elementAddress(p.pos, p.seq, p.base, p.index)
		default:
			dst.base = b.fieldAddress(p.pos, p.base, p.index)
		}
		dst.owner = nil
	}
	if dst.unsigned {
		dst.unsigned = false
		index := dst.index
		if dst.seq.IsArray() {
			index = dst.arrayIndex
		}
		b.checkUnsignedIndex(dst.pos, dst.seq, dst.base, index)
	}
}

func (b *emitter) write(pos token.Pos, dst target, x engine.Reg) {
	b.resolveTarget(&dst)
	if dst.k == engine.Structure && (dst.indirect || dst.global || dst.cell) {
		x = b.freeze(pos, x, engine.Structure)
	}
	switch {
	case dst.blank:
	case dst.cell:
		b.emit(pos, engine.OpWriteCell, dst.base, x, 0)
	case dst.indirect:
		if dst.seq.IsArray() {
			arr := b.arrayData(dst.pos, dst.base, dst.index, engine.OpArrayEdit)
			b.emit(dst.pos, dst.seq.Sequence().Set, arr, dst.arrayIndex, x)
			return
		}
		b.emit(pos, engine.OpWriteRef, dst.base, dst.index, x)
	case dst.global:
		b.emit(pos, b.globalOps(dst.k).Store, dst.base, x, 0)
	case dst.mapIndex:
		b.writeMap(dst.pos, dst.seq, dst.base, dst.index, x)
	case dst.indexed:
		b.emit(dst.pos, dst.seq.Sequence().Set, dst.base, dst.index, x)
	default:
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
		if params != nil {
			src, k = b.argument(e, src, k, params.At(i).Type())
		}
		b.placeOperand(e.Pos(), first, dst, src, k)
		b.temps.Restore(mark)
	}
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
			if !d.blank && !d.cell {
				pc := b.pc()
				b.zero(pos, d.base, b.info.ObjectOf(lhs[i].(*ast.Ident)).Type())
				b.debugWrite(pc, lhs[i], d, d.base)
			}
		}
		return
	}
	first := b.f.Size
	var start engine.Reg
	if t, ok := ast.Unparen(rhs[0]).(*ast.TypeAssertExpr); ok && len(rhs) == 1 && len(dst) == 2 && dst[0].blank {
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
	} else if dst.k.IsComplex() {
		y = b.literal(pos, engine.ComplexSlot(1))
	} else if dst.k.IsFloat() {
		y = b.literal(pos, vm.Number(1))
	} else {
		y = b.literal(pos, vm.Integer(1))
	}
	b.resolveTarget(&dst)
	// Evaluate calls before loading a potentially modified global or element.
	x := dst.base
	if dst.cell {
		x = b.alloc(pos)
		b.emit(pos, engine.OpReadCell, x, dst.base, 0)
	} else if dst.indirect {
		if dst.seq.IsArray() {
			x = b.arrayData(dst.pos, dst.base, dst.index, engine.OpArrayRead)
			b.emit(dst.pos, dst.seq.Sequence().Get, x, x, dst.arrayIndex)
		} else {
			x = b.readRef(pos, dst.base, dst.index)
		}
	} else if dst.global {
		x = b.alloc(pos)
		b.emit(pos, b.globalOps(dst.k).Load, x, dst.base, 0)
	} else if dst.indexed {
		x = b.alloc(pos)
		get := engine.OpMapGet
		if !dst.mapIndex {
			get = dst.seq.Sequence().Get
		}
		b.emit(dst.pos, get, x, dst.base, dst.index)
	}
	pc := b.pc()
	b.binary(pos, dst.k, op, x, x, y)
	b.write(pos, dst, x)
	b.debugWrite(pc, lhs, dst, x)
}

// Fold the back edge only if the entire test is a single direct register
// comparison. Global loads, calls and other effects must run on every visit.
func (b *emitter) countedLoop(start, body engine.Reg, post ast.Stmt) bool {
	inc, ok := post.(*ast.IncDecStmt)
	if !ok || inc.Tok != token.INC || body != start+1 {
		return false
	}
	id, ok := ast.Unparen(inc.X).(*ast.Ident)
	if !ok {
		return false
	}
	r, ok := b.locals[b.info.ObjectOf(id)]
	check := b.f.Code[start]
	// Next increments a full register. A narrow counter must still wrap,
	// including when the loop body assigns its maximum value.
	if !ok || r != check.A || b.typeOf(id).Narrow() {
		return false
	}
	next := vm.Next
	if check.Op == vm.JumpIGeImm {
		next = vm.NextImm
	} else if check.Op != vm.JumpIGe {
		return false
	}
	b.emit(inc.Pos(), next, body, r, check.B)
	return true
}

// Map the typed comparison to its fused branch and complement. Floating
// point complements must also handle unordered (NaN) operands.
type branchPair struct {
	yes, no engine.Opcode
	swap    bool
}

var branches = map[engine.Opcode]branchPair{
	vm.IEq: {vm.JumpIEq, vm.JumpINe, false},
	vm.INe: {vm.JumpINe, vm.JumpIEq, false},
	vm.ILt: {vm.JumpILt, vm.JumpIGe, false},
	vm.IGe: {vm.JumpIGe, vm.JumpILt, false},
	vm.IGt: {vm.JumpILt, vm.JumpIGe, true},
	vm.ILe: {vm.JumpIGe, vm.JumpILt, true},
	vm.FEq: {vm.JumpFEq, vm.JumpFNe, false},
	vm.FNe: {vm.JumpFNe, vm.JumpFEq, false},
	vm.FLt: {vm.JumpFLt, vm.JumpFNotLt, false},
	vm.FLe: {vm.JumpFLe, vm.JumpFNotLe, false},
	vm.FGt: {vm.JumpFLt, vm.JumpFNotLt, true},
	vm.FGe: {vm.JumpFLe, vm.JumpFNotLe, true},
}

// Evaluate both destinations first. A key assignment may change the address
// of a later destination, just as in an ordinary parallel assignment.
func (b *emitter) rangeValues(t *ast.RangeStmt, key, value engine.Reg, keyType, valueType types.Type) {
	var dst [2]target
	for i, e := range [2]ast.Expr{t.Key, t.Value} {
		if e == nil {
			continue
		}
		if t.Tok == token.DEFINE {
			dst[i] = b.identTarget(e.(*ast.Ident), !b.sharedLoopVars(t.Pos()))
		} else {
			dst[i] = b.target(e, true)
		}
	}
	for i, src := range [2]engine.Reg{key, value} {
		if dst[i].k == engine.Void {
			continue
		}
		if dst[i].k.IsInterface() {
			src = b.box(t.Pos(), [2]types.Type{keyType, valueType}[i], src)
		}
		b.write(t.Pos(), dst[i], src)
	}
}

type pendingGoto struct {
	pc    int
	label *ast.Ident
}

// go/types has already checked the target and the scopes a branch may
// enter. Resolve break and continue against the active control stack and
// patch gotos once every statement in this function has a bytecode address.
func (b *emitter) branchStmt(t *ast.BranchStmt) {
	pos := t.Pos()
	switch t.Tok {
	case token.FALLTHROUGH:
		// The next case body follows immediately in source order.
		b.flow.falls = true
		return
	case token.GOTO:
		if b.f.RangeCell == 0 || b.labelScope[b.info.Uses[t.Label]] == b.scope {
			pc := b.emit(pos, vm.Jump, 0, 0, 0)
			b.gotos = append(b.gotos, pendingGoto{pc, t.Label})
			return
		}
	case token.BREAK, token.CONTINUE:
		for c := b.flow; c != nil; c = c.parent {
			if t.Label != nil && t.Label.Name != c.label || t.Tok == token.CONTINUE && !c.loop {
				continue
			}
			pc := b.emit(pos, vm.Jump, 0, 0, 0)
			if t.Tok == token.CONTINUE {
				c.continues = append(c.continues, pc)
			} else {
				c.breaks = append(c.breaks, pc)
			}
			return
		}
	default:
		b.fail(pos, "unsupported branch %s", t.Tok)
	}
	if b.f.RangeCell == 0 {
		b.fail(pos, "unresolved %s target", t.Tok)
	}
	// The target lies outside the synthetic range body. Tell the iterator
	// to stop, recording which branch its caller must perform.
	b.rangeExit(t)
}
