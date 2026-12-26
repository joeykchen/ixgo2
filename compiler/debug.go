package compiler

import (
	"go/ast"
	"go/printer"
	"go/token"
	"go/types"
	"strings"

	"github.com/joeykchen/ixgo2/internal/bytecode"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/typekey"
	"github.com/joeykchen/ixgo2/runtime"
)

func traceName(obj *types.Func) string {
	if recv := obj.Signature().Recv(); recv != nil {
		return methodName(recv.Type(), obj.Name())
	}
	return typekey.Path(obj.Pkg()) + "." + obj.Name()
}

// Promoted method expressions belong to the selected receiver, including
// unnamed embedding structs. Bound method values use the declaring receiver.
func methodName(recv types.Type, name string) string {
	base := types.Unalias(recv)
	p, ptr := base.(*types.Pointer)
	if ptr {
		base = types.Unalias(p.Elem())
	}
	if n, ok := base.(*types.Named); ok && n.Obj().Pkg() != nil {
		part := types.TypeString(n, nilQualifier)
		if ptr {
			part = "(*" + part + ")"
		}
		return typekey.Path(n.Obj().Pkg()) + "." + part + "." + name
	}
	return types.TypeString(recv, typekey.Path) + "." + name
}

func nilQualifier(*types.Package) string { return "" }

func (b *emitter) debugExpr(e ast.Expr, src engine.Reg) {
	address := false
	if unary, ok := e.(*ast.UnaryExpr); ok && unary.Op == token.AND {
		address = true
		e = ast.Unparen(unary.X)
	}
	if id, ok := e.(*ast.Ident); ok {
		if obj, ok := b.info.Uses[id].(*types.Var); ok {
			b.debugRead(id.Pos(), obj, src, address)
		}
	}
}

func (b *emitter) debugRead(pos token.Pos, obj types.Object, src engine.Reg, address bool) {
	b.recordDebug(obj, engine.DebugRef{Pos: pos, PC: b.pc(), Src: src, Address: address})
}

// Copies already have the assigned value in src. An in-place operation or
// zero initialization must finish before its register holds the new value.
func (b *emitter) debugWrite(first engine.Reg, lhs ast.Expr, dst target, src engine.Reg) {
	if b.pc() == first || !dst.k.IsScalar() {
		return
	}
	switch dst.mode {
	case targetLocal, targetCell, targetGlobal:
		id := b.variableExpr(lhs).(*ast.Ident)
		b.recordDebug(b.info.ObjectOf(id), engine.DebugRef{
			Pos: id.Pos(), PC: b.pc() - 1, Src: src,
			After: src == dst.base && dst.mode == targetLocal,
		})
	}
}

// Multiple expressions can share one instruction. Keep the first supported
// read, otherwise report a scalar assignment at the same PC.
func (b *emitter) recordDebug(obj types.Object, r engine.DebugRef) {
	refs := b.f.Refs
	if len(refs) > 0 && refs[len(refs)-1].PC == r.PC {
		return
	}
	if b.debugSymbols == nil {
		b.debugSymbols = make(map[types.Object]engine.DebugRef)
	}
	ref, found := b.debugSymbols[obj]
	if !found {
		ref = debugObject(obj)
		if ref.Name != "" {
			ref.Kind = b.kind(obj.Type(), r.Pos)
		}
		b.debugSymbols[obj] = ref
	}
	if ref.Name == "" || r.Address && ref.Kind == engine.Callable {
		return
	}
	ref.PC, ref.Pos, ref.Src = r.PC, r.Pos, r.Src
	ref.Address, ref.After = r.Address, r.After
	b.f.Refs = append(refs, ref)
}

// Project declarations to data. No checker scopes survive publication.
func debugObject(obj types.Object) engine.DebugRef {
	r := engine.DebugRef{Name: obj.Name(), Decl: obj.Pos()}
	_, r.Function = obj.(*types.Func)
	if t, ok := types.Unalias(obj.Type()).(*types.Signature); ok {
		if t.Recv() != nil || t.Variadic() || t.Params().Len()+t.Results().Len() > bytecode.MaxDebugParams {
			return engine.DebugRef{}
		}
		r.Signature = &bytecode.DebugSignature{Params: debugFields(t.Params()), Results: debugFields(t.Results())}
	} else {
		r.Basic = debugBasic(obj.Type())
	}
	if !r.ValidType() {
		return engine.DebugRef{}
	}
	return r
}

func debugBasic(typ types.Type) uint8 {
	t, ok := types.Unalias(typ).(*types.Basic)
	if !ok {
		return 0
	}
	switch t.Name() {
	case "byte":
		return bytecode.DebugByte
	case "rune":
		return bytecode.DebugRune
	}
	return uint8(t.Kind())
}

func debugFields(tuple *types.Tuple) []bytecode.DebugField {
	if tuple.Len() == 0 {
		return nil
	}
	fields := make([]bytecode.DebugField, tuple.Len())
	for i := range fields {
		v := tuple.At(i)
		fields[i] = bytecode.DebugField{Name: v.Name(), Basic: debugBasic(v.Type()), Pos: v.Pos()}
	}
	return fields
}

// AsVar returns a detached value and its variable declaration.
func AsVar(d *runtime.DebugInfo) (*types.Var, any, bool) {
	if obj, ok := Object(d).(*types.Var); ok {
		if v := engine.DebugSnapshot(d); v != nil {
			return obj, v, true
		}
	}
	return nil, nil, false
}

// AsFunc returns the declaration of a direct function operand.
func AsFunc(d *runtime.DebugInfo) (*types.Func, bool) {
	fn, ok := Object(d).(*types.Func)
	return fn, ok
}

// Object identifies the source declaration, when available.
func Object(d *runtime.DebugInfo) types.Object {
	obj, _ := engine.DebugDeclaration(d, decodeDebug).(types.Object)
	return obj
}

func decodeDebug(r engine.DebugRef) any {
	if s := r.Signature; s != nil {
		sig := types.NewSignatureType(nil, nil, nil, decodeFields(s.Params), decodeFields(s.Results), false)
		if r.Function {
			return types.NewFunc(r.Decl, nil, r.Name, sig)
		}
		return types.NewVar(r.Decl, nil, r.Name, sig)
	}
	return types.NewVar(r.Decl, nil, r.Name, decodeBasic(r.Basic))
}

func decodeBasic(b uint8) types.Type {
	switch b {
	case bytecode.DebugByte:
		return types.Universe.Lookup("byte").Type()
	case bytecode.DebugRune:
		return types.Universe.Lookup("rune").Type()
	}
	return types.Typ[b]
}

func decodeFields(fields []bytecode.DebugField) *types.Tuple {
	vars := make([]*types.Var, len(fields))
	for i, f := range fields {
		vars[i] = types.NewVar(f.Pos, nil, f.Name, decodeBasic(f.Basic))
	}
	return types.NewTuple(vars...)
}

// DebugString formats the source declaration or the supplied expression.
func DebugString(d *runtime.DebugInfo) string {
	if obj := Object(d); obj != nil {
		return obj.String()
	}
	if d == nil || d.Expr == nil {
		return ""
	}
	// An expression needs no import sorting or file parsing. Keep the
	// original literal spelling when presenting a caller-supplied AST.
	var buf strings.Builder
	cfg := printer.Config{Mode: printer.UseSpaces | printer.TabIndent, Tabwidth: 8}
	if cfg.Fprint(&buf, token.NewFileSet(), d.Expr) != nil {
		return ""
	}
	return buf.String()
}
