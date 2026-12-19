package compiler

import (
	"go/ast"
	"go/printer"
	"go/token"
	"go/types"
	"strings"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/typetable"
	"github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/typegraph"
)

func traceName(obj *types.Func) string {
	if recv := obj.Signature().Recv(); recv != nil {
		return methodName(recv.Type(), obj.Name())
	}
	return packagePath(obj.Pkg()) + "." + obj.Name()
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
		return packagePath(n.Obj().Pkg()) + "." + part + "." + name
	}
	return types.TypeString(recv, packagePath) + "." + name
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
	if b.pc() == first || dst.blank || dst.indirect || dst.indexed || !dst.k.IsScalar() {
		return
	}
	id, ok := b.variableExpr(lhs).(*ast.Ident)
	if !ok {
		return
	}
	b.recordDebug(b.info.ObjectOf(id), engine.DebugRef{
		Pos: id.Pos(), PC: b.pc() - 1, Src: src,
		After: src == dst.base && !dst.cell && !dst.global,
	})
}

// Multiple expressions can share one instruction. Keep the first supported
// read, otherwise report a scalar assignment at the same PC.
func (b *emitter) recordDebug(obj types.Object, r engine.DebugRef) {
	refs := b.f.Refs
	if len(refs) > 0 && refs[len(refs)-1].PC == r.PC {
		return
	}
	if b.debugSymbols == nil {
		b.debugSymbols = make(map[types.Object]types.Object)
	}
	symbol, found := b.debugSymbols[obj]
	if !found {
		symbol = debugObject(obj)
		b.debugSymbols[obj] = symbol
	}
	if symbol == nil {
		return
	}
	r.Name, r.Decl = symbol.Name(), symbol.Pos()
	_, r.Function = symbol.(*types.Func)
	r.Kind = b.kind(symbol.Type(), r.Pos)
	if r.Address && r.Kind == engine.Callable {
		return
	}
	b.f.Refs = append(refs, engine.DebugOperand{DebugRef: r, Object: symbol})
}

// Rebuild only detached symbols. Keeping checker objects would retain the
// entire package, including its scopes and all local declarations.
func debugObject(obj types.Object) types.Object {
	var typ types.Type
	switch t := types.Unalias(obj.Type()).(type) {
	case *types.Basic:
		if t.Kind() == types.UnsafePointer {
			return nil
		}
		typ = t
	case *types.Signature:
		if t.Recv() != nil || t.Variadic() || t.Params().Len()+t.Results().Len() > typetable.MaxDebugParams {
			return nil
		}
		in, out := debugTuple(t.Params()), debugTuple(t.Results())
		if in.Len() != t.Params().Len() || out.Len() != t.Results().Len() {
			return nil
		}
		sig := types.NewSignatureType(nil, nil, nil, in, out, false)
		if _, ok := obj.(*types.Func); ok {
			return types.NewFunc(obj.Pos(), nil, obj.Name(), sig)
		}
		typ = sig
	default:
		return nil
	}
	return types.NewVar(obj.Pos(), nil, obj.Name(), typ)
}

func debugTuple(tuple *types.Tuple) *types.Tuple {
	var vars []*types.Var
	for v := range tuple.Variables() {
		t, ok := types.Unalias(v.Type()).(*types.Basic)
		if !ok || t.Kind() == types.UnsafePointer {
			return nil
		}
		vars = append(vars, types.NewVar(v.Pos(), nil, v.Name(), t))
	}
	return types.NewTuple(vars...)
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

func decodeDebug(table typetable.Table, refs []engine.DebugOperand) {
	tt, err := typegraph.Table(table).Decode()
	if err != nil {
		panic(err)
	}
	for i, typ := range tt {
		r := &refs[i]
		if r.Function {
			r.Object = types.NewFunc(r.Decl, nil, r.Name, typ.(*types.Signature))
		} else {
			r.Object = types.NewVar(r.Decl, nil, r.Name, typ)
		}
	}
}

func encodeDebug(objects []any) (typetable.Table, error) {
	ts := make([]types.Type, len(objects))
	for j, obj := range objects {
		ts[j] = obj.(types.Object).Type()
	}
	table, err := typegraph.Encode(ts...)
	return typetable.Table(table), err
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
