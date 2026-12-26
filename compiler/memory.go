package compiler

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/typecheck"
)

func pointerElement(t types.Type) bool {
	switch e := types.Unalias(t).(type) {
	case *types.Basic:
		return e.Kind() != types.UnsafePointer
	case *types.Interface:
		return e.Empty()
	}
	return false
}

// pointerType returns the pointer representation of a type after aliases and
// named wrappers have been resolved. Pointer-based lowering uses the same
// underlying element regardless of which syntax introduced the type.
func pointerType(t types.Type) (*types.Pointer, bool) {
	if t == nil {
		return nil, false
	}
	p, ok := t.Underlying().(*types.Pointer)
	return p, ok
}

// Direct pointer arguments and boxed typed nils share the same public types.
func (c *compiler) hostPointerType(t types.Type) reflect.Type {
	p, ok := types.Unalias(t).(*types.Pointer)
	if !ok || !pointerElement(p.Elem()) {
		return nil
	}
	return c.reflectView(p).(reflect.Type)
}

func isPointer(typ types.Type) bool {
	_, ok := pointerType(typ)
	return ok
}

// Explicit address-taking and implicit pointer method calls use the same
// per-activation cells as closures. The cell can outlive a growing VM stack.
func (c *compiler) captureAddress(e ast.Expr) {
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		if v, ok := c.info.Uses[x].(*types.Var); ok {
			c.captureLocal(v)
		}
	case *ast.IndexExpr:
		if _, ok := c.info.TypeOf(x.X).Underlying().(*types.Array); ok {
			c.captureAddress(x.X)
		}
	case *ast.SelectorExpr:
		if !isPointer(c.info.TypeOf(x.X)) {
			c.captureAddress(x.X)
		}
	}
}

// A captured local and its address must share one allocation, including
// when the address is taken after the closure has escaped.
func (b *emitter) boxCell(pos token.Pos, dst, src engine.Reg) {
	op := engine.OpBox
	if b.p.Finalizers {
		op = engine.OpHeapObject
	}
	b.emit(pos, op, dst, src, 0)
}

func (b *emitter) newPointer(pos token.Pos, src engine.Reg) engine.Reg {
	dst := b.alloc(pos)
	b.boxCell(pos, dst, src)
	return dst
}

// Only stable cells and global slots may become script-visible pointers.
// Store the field offset separately, so assigning a fresh record to the
// owner does not detach existing pointers to its fields.
func (b *emitter) addressOf(e ast.Expr) engine.Reg {
	switch x := b.variableExpr(e).(type) {
	case *ast.Ident:
		obj := b.info.ObjectOf(x)
		if h := b.hosts[obj]; h.address != nil {
			return b.hostAddress(e.Pos(), h)
		}
		if b.captured[obj] {
			return b.prepareCell(e.Pos(), b.local(obj), b.typeOf(x))
		}
		if g, ok := b.globals[obj]; ok {
			dst := b.alloc(e.Pos())
			b.emit(e.Pos(), engine.OpGlobalAddr, dst, g, 0)
			return dst
		}
	case *ast.IndexExpr:
		if b.memoryViews && (b.typeOf(x) == engine.ByteKind || b.typeOf(x) == engine.Integer) && b.privateData(x.X) {
			return b.dataPointer(x.X, x.Index, true)
		}
		src, field, seq := b.sliceSource(x.X)
		// Evaluate the index before the view can fault on a nil pointer.
		index := b.expr(x.Index)
		src = b.arrayDataKind(x.Lbrack, src, field, seq, engine.OpArrayView)
		if b.unsignedBound(x.Index) {
			b.checkUnsignedIndex(x.Lbrack, seq, src, index)
		}
		return b.elementAddress(x.Lbrack, seq, src, index)
	case *ast.StarExpr:
		// &*p checks for nil without loading the pointed-to value.
		p := b.expr(x.X)
		b.emit(x.Star, engine.OpCheckReceiver, p, 0, 0)
		return p
	case *ast.CompositeLit:
		return b.newPointer(e.Pos(), b.expr(e))
	case *ast.SelectorExpr:
		owner, index := b.fieldTarget(x, nil)
		return b.fieldAddress(e.Pos(), owner, index)
	}
	b.fail(e.Pos(), "unsupported address expression %T", e)
	return 0
}

func (b *emitter) elementAddress(pos token.Pos, seq engine.Kind, src, index engine.Reg) engine.Reg {
	seq = seq.SequenceKind()
	if !seq.IsSlice() {
		b.fail(pos, "unsupported element address")
	}
	d := b.alloc(pos)
	return b.planned(pos, d, &engine.SequenceCall{Kind: seq, Op: "address", Dst: d, Src: src, Lo: index})
}

func (b *emitter) addressConversion(t *ast.CallExpr, from, to engine.Kind) engine.Reg {
	pos := callPos(t)
	arg := t.Args[0]
	if from == to || from == engine.UntypedNil {
		return b.expr(arg)
	}
	if from == engine.UintptrKind && to == engine.OpaqueKind {
		return b.virtualAddress(arg)
	}
	if from == engine.OpaqueKind && to == engine.UintptrKind {
		first := b.f.Size
		src := b.expr(arg)
		if b.fixed != nil && int(src) >= first && !b.fixed[src] {
			b.ptrTemps = append(b.ptrTemps, src)
		}
		dst := b.alloc(pos)
		return b.planned(pos, dst, &engine.AddressPlan{Op: engine.AddressToken, Dst: dst, Src: src})
	}
	if !from.IsAddress() || !to.IsAddress() {
		b.fail(pos, "unsupported address conversion from %s to %s", from, to)
	}
	pointer := b.info.TypeOf(arg)
	if to == engine.PointerKind {
		pointer = b.info.TypeOf(t)
	}
	p, ok := pointerType(pointer)
	if !ok {
		b.fail(pos, "unsupported address conversion from %s to %s", from, to)
	}
	elem, wrappers := addressLayout(p.Elem().Underlying())
	id := b.typeID(elem)
	src, dst := b.expr(arg), b.alloc(pos)
	if to == engine.OpaqueKind {
		for range wrappers {
			src = b.planned(pos, dst, &engine.AddressPlan{Op: engine.UnwrapAddress, Dst: dst, Src: src})
		}
		return b.planned(pos, dst, &engine.AddressPlan{
			Op: engine.EraseAddress, Dst: dst, Src: src, Element: id, Array: b.arraySpan(elem, pos),
		})
	}
	b.planned(pos, dst, &engine.AddressPlan{Op: engine.ProjectAddress, Dst: dst, Src: src, Element: id})
	for range wrappers {
		b.planned(pos, dst, &engine.AddressPlan{Op: engine.WrapAddress, Dst: dst, Src: dst})
	}
	return dst
}

// Numeric and boolean fields share slots by position, independent of names, tags and
// blank identifiers. A record with one record field has the child's layout.
func addressLayout(t types.Type) (types.Type, int) {
	s, ok := t.(*types.Struct)
	if !ok {
		return t, 0
	}
	depth := 0
	for s.NumFields() == 1 {
		child, ok := s.Field(0).Type().Underlying().(*types.Struct)
		if !ok {
			break
		}
		s = child
		depth++
	}
	fields := make([]*types.Var, s.NumFields())
	for i := range fields {
		basic, ok := s.Field(i).Type().Underlying().(*types.Basic)
		if !ok || basic.Info()&(types.IsNumeric|types.IsBoolean) == 0 {
			return t, 0
		}
		fields[i] = types.NewField(token.NoPos, nil, "_", basic, false)
	}
	return types.NewStruct(fields, nil), depth
}

func (b *emitter) prepareCell(pos token.Pos, p engine.Reg, k engine.Kind) engine.Reg {
	if !b.scalarViews || !isViewKind(k) {
		return p
	}
	return b.planned(pos, p, &engine.ViewPlan{Op: "cell", Dst: p, Kind: k})
}

func (b *emitter) memoryView(name string, t *ast.CallExpr) engine.Reg {
	e, pos := t.Args[0], callPos(t)
	if name == "SliceData" {
		return b.dataPointer(e, nil, b.privateData(e))
	}
	src := b.snapshot(e)
	dst := b.alloc(pos)
	if name == "StringData" {
		return b.planned(pos, dst, &engine.ViewPlan{
			Op: name, Dst: dst, Src: src, Element: b.typeID(types.Typ[types.Byte]),
			Literal: b.info.Types[e].Value != nil, Owned: b.privateData(e),
		})
	}
	n := b.expr(t.Args[1])
	k := b.memoryViewKind(name, b.info.TypeOf(e), pos)
	return b.planned(pos, dst, &engine.ViewPlan{Op: name, Dst: dst, Src: src, Arg: n, Kind: k})
}

func isViewKind(k engine.Kind) bool {
	_, ok := engine.ViewTypes[k]
	return ok
}

func (b *emitter) memoryViewKind(name string, typ types.Type, pos token.Pos) engine.Kind {
	p, ok := pointerType(typ)
	if !ok {
		b.fail(pos, "unsupported unsafe.%s argument", name)
	}
	k := b.kind(p.Elem(), pos)
	if !isViewKind(k) {
		b.fail(pos, "unsupported unsafe.%s element %s", name, k)
	}
	return k
}

func (b *emitter) dataPointer(e, index ast.Expr, owned bool) engine.Reg {
	src, field, seq := b.sliceSource(e)
	src = b.arrayDataKind(e.Pos(), src, field, seq, engine.OpArrayView)
	k := seq.SequenceKind()
	if k != engine.Integers && k != engine.ByteSlice {
		b.fail(e.Pos(), "unsupported unsafe.SliceData argument %s", k)
	}
	elem := types.Typ[types.Byte]
	if k == engine.Integers {
		elem = types.Typ[types.Int]
	}
	plan := &engine.ViewPlan{Op: "SliceData", Src: src, Kind: k, Element: b.typeID(elem), Owned: owned, Indexed: index != nil}
	if index != nil {
		plan.Arg = b.expr(index)
	}
	plan.Dst = b.alloc(e.Pos())
	return b.planned(e.Pos(), plan.Dst, plan)
}

// A slice header does not encode its owner. Grant a data pointer only for
// a proven private allocation, including single-assignment local aliases.
// Reject assignments, address-taken headers and captures conservatively.
func usesMemoryViews(pkg *types.Package, info *types.Info) (data, scalar bool) {
	if !slices.Contains(pkg.Imports(), types.Unsafe) {
		return false, false
	}
	for _, obj := range info.Uses {
		if obj.Pkg() != types.Unsafe {
			continue
		}
		switch obj.Name() {
		case "Slice", "String":
			// Only a view over &x needs a scalar backed by an array.
			return true, true
		case "Pointer", "Add", "StringData", "SliceData":
			data = true
		}
	}
	return data, false
}

// A parameter or receiver can supply its register directly until an
// assignment or an address escape makes its pointer value mutable.
// The storage it points to is still read separately at every access.
func (c *compiler) stablePointerParam(obj types.Object) bool {
	v, ok := obj.(*types.Var)
	if !ok || (v.Kind() != types.ParamVar && v.Kind() != types.RecvVar) || !isPointer(v.Type()) {
		return false
	}
	_, changed := c.viewOrigins[v]
	return !changed
}

// Track pointer reassignment for parameters and array bounds,
// as well as slice origins in packages that use unsafe memory views.
func (c *compiler) viewAssignment(n ast.Node) {
	record := func(e ast.Expr, rhs ast.Expr) {
		if id, ok := ast.Unparen(e).(*ast.Ident); ok {
			obj := c.info.ObjectOf(id)
			if obj == nil {
				return
			}
			if !c.memoryViews {
				p, ok := pointerType(obj.Type())
				if !ok {
					return
				}
				if _, array := p.Elem().Underlying().(*types.Array); !array && c.info.Defs[id] != nil {
					return
				}
			}
			if c.viewOrigins == nil {
				c.viewOrigins = make(map[types.Object]ast.Expr)
			}
			if c.info.Defs[id] == nil {
				rhs = nil
			}
			c.viewOrigins[obj] = rhs
		}
	}
	switch x := n.(type) {
	case *ast.UnaryExpr:
		// &p allows a write through an alias. Taking the address of a
		// field of *p, however, does not expose the pointer variable.
		if x.Op == token.AND && isPointer(c.info.TypeOf(x.X)) {
			record(x.X, nil)
		}
	case *ast.AssignStmt:
		for j, e := range x.Lhs {
			var rhs ast.Expr
			if len(x.Lhs) == len(x.Rhs) {
				rhs = x.Rhs[j]
			}
			record(e, rhs)
		}
	case *ast.ValueSpec:
		if len(x.Names) == len(x.Values) {
			for j, e := range x.Names {
				record(e, x.Values[j])
			}
		}
	case *ast.RangeStmt:
		if x.Tok == token.ASSIGN {
			record(x.Key, nil)
			record(x.Value, nil)
		}
	}
}

func (b *emitter) privateData(e ast.Expr) bool {
	for e != nil {
		switch v := ast.Unparen(e).(type) {
		case *ast.Ident:
			if _, ok := b.globals[b.info.ObjectOf(v)]; ok && b.typeOf(v).IsArray() {
				return true
			}
			obj, ok := b.localObject(v)
			if !ok {
				return false
			}
			if b.typeOf(v).IsArray() {
				return true
			}
			if b.captured[obj] {
				return false
			}
			e = b.viewOrigins[obj]
		case *ast.SliceExpr:
			e = v.X
		case *ast.CompositeLit:
			return b.typeOf(v).IsSlice()
		case *ast.CallExpr:
			if b.info.Types[v.Fun].IsType() {
				return b.typeOf(v) == engine.ByteSlice && b.typeOf(v.Args[0]) == engine.Text
			}
			fn, ok := b.namedObject(v.Fun).(*types.Builtin)
			return ok && (fn.Name() == "make" || fn.Name() == "Slice" || fn.Name() == "String")
		default:
			return false
		}
	}
	return false
}

// localObject resolves an expression to the emitter's local storage. Keeping
// this lookup in one place makes ownership walks reject globals and unknown
// identifiers consistently.
func (b *emitter) localObject(e ast.Expr) (types.Object, bool) {
	id, ok := ast.Unparen(e).(*ast.Ident)
	if !ok {
		return nil, false
	}
	obj := b.info.ObjectOf(id)
	_, ok = b.locals[obj]
	return obj, ok
}

func (b *emitter) arraySpan(elem types.Type, pos token.Pos) *engine.ArraySpan {
	a, ok := elem.(*types.Array)
	if !ok {
		return nil
	}
	k := b.kind(a, pos)
	if k.SlotArray() || !k.SequenceKind().IsSlice() {
		return &engine.ArraySpan{} // retain ownership checks even without element pointers
	}
	width := typecheck.Sizes.Sizeof(a.Elem())
	return &engine.ArraySpan{Element: b.typeID(a.Elem().Underlying()), Length: k.ArrayLen(), Width: int(width)}
}

// A direct round trip preserves the original VM pointer and its bounds.
// Only the constant zero can form a pointer without such a source.
func (b *emitter) virtualAddress(e ast.Expr) engine.Reg {
	if v := b.constantValue(e); v != nil && constant.Sign(v) == 0 {
		return b.literal(e.Pos(), engine.Slot{})
	}
	x := ast.Unparen(e)
	var delta ast.Expr
	var sub bool
	if op, ok := x.(*ast.BinaryExpr); ok && (op.Op == token.ADD || op.Op == token.SUB) {
		x, delta, sub = ast.Unparen(op.X), op.Y, op.Op == token.SUB
	}
	c, ok := x.(*ast.CallExpr)
	if !ok || !b.info.Types[c.Fun].IsType() || b.typeOf(c) != engine.UintptrKind || b.typeOf(c.Args[0]) != engine.OpaqueKind {
		b.fail(e.Pos(), "uintptr conversion requires a direct unsafe.Pointer round trip")
	}
	if delta == nil {
		return b.expr(c.Args[0])
	}
	return b.shiftAddress(c.Args[0], delta, sub)
}

func (b *emitter) shiftAddress(base, delta ast.Expr, sub bool) engine.Reg {
	src := b.snapshot(base)
	off := b.expr(delta)
	wide := b.typeOf(delta).WideUnsigned()
	dst := b.alloc(base.Pos())
	return b.planned(base.Pos(), dst, &engine.AddressPlan{Op: engine.OffsetAddress, Dst: dst, Src: src, Offset: off, Subtract: sub, Wide: wide})
}
