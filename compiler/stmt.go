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

func (b *emitter) condition(pos token.Pos, src engine.Reg, when bool) int {
	op := vm.False
	if when {
		op = vm.True
	}
	return b.emit(pos, op, 0, src, 0)
}

func (b *emitter) labeled(s ast.Stmt) (ast.Stmt, string) {
	var label string
	for {
		l, ok := s.(*ast.LabeledStmt)
		if !ok {
			return s, label
		}
		label = l.Label.Name
		if b.labels == nil {
			b.labels = make(map[string]engine.Reg)
		}
		b.labels[label] = b.pc()
		s = l.Stmt
	}
}

// Append jumps to the same destination as the surrounding condition.
// A short circuit in the opposite direction skips only the right operand.
func (b *emitter) branch(jumps []int, e ast.Expr, when bool) []int {
	switch n := ast.Unparen(e).(type) {
	case *ast.UnaryExpr:
		if n.Op == token.NOT {
			return b.branch(jumps, n.X, !when)
		}
	case *ast.BinaryExpr:
		if n.Op == token.LAND || n.Op == token.LOR {
			short := n.Op == token.LOR
			if short == when {
				jumps = b.branch(jumps, n.X, when)
				return b.branch(jumps, n.Y, when)
			}
			skip := b.branch(nil, n.X, short)
			jumps = b.branch(jumps, n.Y, when)
			b.patchAll(skip)
			return jumps
		}
		if n.Op.Precedence() == token.EQL.Precedence() && b.info.Types[n].Value == nil {
			if pair, ok := b.comparisonBranch(n.X, n.Y, n.Op); ok {
				return append(jumps, b.emitComparison(n, pair, when))
			}
		}
	}
	return append(jumps, b.condition(e.Pos(), b.expr(e), when))
}

func (b *emitter) emitComparison(t *ast.BinaryExpr, pair branchPair, when bool) int {
	op := pair.no
	if when {
		op = pair.yes
	}
	x := b.expr(t.X)
	if pair.swap {
		return b.emit(t.OpPos, op, 0, b.expr(t.Y), x)
	}
	if vm.JumpIEq <= op && op <= vm.JumpIGe {
		if n, ok := b.intImmediate(t.Y); ok {
			return b.emit(t.OpPos, vm.JumpIEqImm+(op-vm.JumpIEq), 0, x, n)
		}
	}
	return b.emit(t.OpPos, op, 0, x, b.expr(t.Y))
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
	s, label := b.labeled(s)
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
		skip := b.branch(nil, t.Cond, false)
		b.stmt(t.Body)
		if t.Else != nil {
			end := b.jump(pos, 0)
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
			b.flow.breaks = b.branch(nil, t.Cond, false)
		}
		body := b.pc()
		b.loopBody(t.Body)
		if !b.sharedLoops[t] {
			b.nextIteration(t.Init)
		}
		if !b.countedLoop(start, body, t.Post) {
			b.stmt(t.Post)
			b.jump(pos, start)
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
				b.storeTarget(pos, b.localTarget(obj, k), result+engine.Reg(i))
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
	b.returnRegister(pos, result)
}

func (b *emitter) loadResults(pos token.Pos) engine.Reg {
	result := b.reserve(pos, len(b.f.Results))
	for i, k := range b.f.Results {
		b.move(pos, result+engine.Reg(i), b.readLocal(pos, b.results.At(i)), k)
	}
	return result
}

// Continue runs the post statement or requests the next range result.
func (b *emitter) loopBody(body *ast.BlockStmt) {
	b.stmt(body)
	b.patchAll(b.flow.continues)
}

func (b *emitter) rangeStmt(t *ast.RangeStmt, label string) {
	if t.Tok == token.DEFINE && b.sharedLoops[t] {
		for _, e := range [2]ast.Expr{t.Key, t.Value} {
			if id, ok := e.(*ast.Ident); ok && b.captured[b.info.Defs[id]] {
				b.identTarget(id, true) // One cell per loop entry, before the back edge.
			}
		}
	}
	typ := b.info.TypeOf(t.X)
	switch u := typ.Underlying().(type) {
	case *types.Map:
		b.rangeMap(t, u, label)
	case *types.Chan:
		b.rangeChannel(t, u, label)
	case *types.Signature:
		b.rangeFunc(t, u, label)
	default:
		b.rangeSequence(t, typ, label)
	}
}

// Trailing blanks are equivalent to missing range variables. A blank key
// still reserves the first slot when the value is used.
func rangeArity(t *ast.RangeStmt) int {
	n := 0
	for i, e := range [2]ast.Expr{t.Key, t.Value} {
		if id, ok := ast.Unparen(e).(*ast.Ident); e != nil && (!ok || id.Name != "_") {
			n = i + 1
		}
	}
	return n
}

func (b *emitter) rangeSequence(t *ast.RangeStmt, typ types.Type, label string) {
	pos := t.Pos()
	k := b.kind(typ, t.X.Pos())
	pointer := k == engine.PointerKind
	if pointer {
		k = b.arraySequenceKind(t.X, k)
		typ = typ.Underlying().(*types.Pointer).Elem()
	}
	underlying := typ.Underlying()
	wantValue := rangeArity(t) == 2
	var seq, n engine.Reg
	var keyType, elemType types.Type
	keyType = types.Typ[types.Int]
	check := vm.JumpIGe
	switch {
	case k.IsInteger():
		keyType = typ
		if !k.WideUnsigned() {
			if imm, ok := b.intImmediate(t.X); ok {
				n, check = imm, vm.JumpIGeImm
				break
			}
		}
		n = b.snapshot(t.X)
	case k.IsArray():
		elemType = underlying.(*types.Array).Elem()
		if wantValue || !b.constantArrayLen(t.X) {
			seq = b.snapshot(t.X)
		}
		n = b.sequenceBound(pos, k, seq, false)
	case k.IsSlice(), k == engine.Text:
		elemType = types.Typ[types.Rune]
		if k.IsSlice() {
			elemType = underlying.(*types.Slice).Elem()
		}
		seq = b.snapshot(t.X)
		n = b.alloc(pos)
		b.emit(pos, k.Sequence().Length, n, seq, 0)
	default:
		b.fail(pos, "range requires an integer, slice, array or string")
	}
	idx := b.alloc(pos)
	if k == engine.Text {
		b.alloc(pos) // idx+1 holds the decoded rune width across the body
	}
	b.zeroRegister(pos, idx)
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
	} else if wantValue {
		// Both assignments can alias the element. Save it before writing the key.
		elem = b.alloc(pos)
		source := seq
		if pointer {
			source = b.arrayData(pos, seq, 0, engine.OpArrayRead)
		}
		b.emit(pos, k.Sequence().Get, elem, source, idx)
	}
	b.rangeValues(t, idx, elem, keyType, elemType)
	b.loopBody(t.Body)
	// Strings advance by rune width. Wide unsigned bounds use a separate
	// comparison and cannot share the increment with the test.
	if k == engine.Text || !b.emitNext(pos, start, idx) {
		step := idx + 1
		if k != engine.Text {
			step = b.literal(pos, vm.Integer(1))
		}
		b.emit(pos, vm.IAdd, idx, idx, step)
		b.jump(pos, start)
	}
	b.end()
}

func (b *emitter) rangeTarget(t *ast.RangeStmt, e ast.Expr) target {
	if e == nil {
		return target{}
	}
	if t.Tok == token.DEFINE {
		return b.identTarget(e.(*ast.Ident), !b.sharedLoops[t])
	}
	return b.target(e, true)
}

// Evaluate both destinations first. A key assignment may change the address
// of a later destination, just as in an ordinary parallel assignment.
func (b *emitter) rangeValues(t *ast.RangeStmt, key, value engine.Reg, keyType, valueType types.Type) {
	keyDst := b.rangeTarget(t, t.Key)
	valueDst := b.rangeTarget(t, t.Value)
	write := func(lhs ast.Expr, dst target, src engine.Reg, typ types.Type) {
		if dst.mode == targetBlank {
			return
		}
		if dst.k.IsInterface() {
			src = b.box(t.Pos(), typ, src)
		}
		b.writeAssigned(t.Pos(), lhs, dst, src)
	}
	write(t.Key, keyDst, key, keyType)
	write(t.Value, valueDst, value, valueType)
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
	if !ok {
		return false
	}
	// Next increments a full register. A narrow counter must still wrap,
	// including when the loop body assigns its maximum value.
	k := b.typeOf(id)
	pc := b.pc()
	if k.Narrow() || !b.emitNext(inc.Pos(), start, r) {
		return false
	}
	b.debugWrite(pc, id, target{mode: targetLocal, base: r, k: k}, r)
	return true
}

// Counted loops and integer or sequence ranges reuse their initial guard.
func (b *emitter) emitNext(pos token.Pos, start, index engine.Reg) bool {
	check := b.f.Code[start]
	if check.A != index {
		return false
	}
	next := vm.Next
	if check.Op == vm.JumpIGeImm {
		next = vm.NextImm
	} else if check.Op != vm.JumpIGe {
		return false
	}
	b.emit(pos, next, start+1, index, check.B)
	return true
}

func (b *emitter) switchCase(jumps []int, tag, e ast.Expr, src engine.Reg) []int {
	if tag == nil && !b.typeOf(e).IsInterface() {
		return b.branch(jumps, e, true)
	}
	pos, y := e.Pos(), b.expr(e)
	if tag != nil {
		if pair, ok := b.comparisonBranch(tag, e, token.EQL); ok {
			return append(jumps, b.emit(pos, pair.yes, 0, src, y))
		}
	}
	test := b.temporary(pos, engine.Boolean)
	if tag == nil {
		// Compare the implicit true with the case's dynamic type and value.
		truth := b.boxConstant(pos, types.Typ[types.Bool], constant.MakeBool(true))
		b.emit(pos, engine.OpInterfaceEqual, test, truth, y)
	} else {
		b.equal(pos, token.EQL, test, tag, e, src, y)
	}
	return append(jumps, b.condition(pos, test, true))
}

// Only a bound, single non-nil type needs the narrowed value.
func (b *emitter) narrowsGuard(c *ast.CaseClause) bool {
	return len(c.List) == 1 && b.info.Implicits[c] != nil && !b.info.Types[c.List[0]].IsNil()
}

func (b *emitter) typeCase(c *ast.CaseClause, tag, e ast.Expr, src, pair engine.Reg) int {
	if b.info.Types[e].IsNil() {
		b.emit(e.Pos(), engine.OpNilRef, pair+1, src, 0)
	} else {
		site := b.assertionSite(c.Pos(), tag, e, !b.narrowsGuard(c))
		b.emit(c.Pos(), engine.OpAssertOK, pair, src, site)
	}
	return b.emit(e.Pos(), vm.True, 0, pair+1, 0)
}

func (b *emitter) switchMatch(jumps []int, clause *ast.CaseClause, tag, e ast.Expr, src, pair engine.Reg, typed bool) []int {
	if typed {
		return append(jumps, b.typeCase(clause, tag, e, src, pair))
	}
	return b.switchCase(jumps, tag, e, src)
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
	// A miss leaves the switch unless a default clause claims that jump.
	miss := &b.flow.breaks
	mark := b.temps.Mark()
	for i, s := range body.List {
		clause := s.(*ast.CaseClause)
		if clause.List == nil {
			miss = &matches[i]
		}
		for _, e := range clause.List {
			matches[i] = b.switchMatch(matches[i], clause, tag, e, src, pair, typed)
			b.temps.Restore(mark)
		}
	}
	*miss = append(*miss, b.jump(body.Pos(), 0))
	for i, s := range body.List {
		clause := s.(*ast.CaseClause)
		b.patchAll(matches[i])
		if obj := b.info.Implicits[clause]; obj != nil {
			value := src
			if b.narrowsGuard(clause) {
				value = pair
			}
			dst := b.local(obj)
			if b.captured[obj] {
				b.boxCell(clause.Pos(), dst, value)
			} else {
				b.move(clause.Pos(), dst, value, b.kind(obj.Type(), obj.Pos()))
			}
		}
		b.flow.falls = false
		for _, stmt := range clause.Body {
			b.stmt(stmt)
		}
		if !b.flow.falls && i+1 < len(body.List) {
			b.flow.breaks = append(b.flow.breaks, b.jump(clause.Pos(), 0))
		}
	}
	b.end()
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
			pc := b.jump(pos, 0)
			b.gotos = append(b.gotos, pendingGoto{pc, t.Label})
			return
		}
	case token.BREAK, token.CONTINUE:
		for c := b.flow; c != nil; c = c.parent {
			if t.Label != nil && t.Label.Name != c.label || t.Tok == token.CONTINUE && !c.loop {
				continue
			}
			pc := b.jump(pos, 0)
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
