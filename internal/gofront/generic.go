package gofront

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"

	"github.com/joeykchen/ixgo2/internal/typecheck"
	"golang.org/x/tools/go/types/typeutil"
)

// Template keeps the declaration and its immutable file scope.
type Template struct {
	SharedLoopVars bool // use the declaration file version at every instantiation
	Decl           *ast.FuncDecl
	file           *types.Scope
	Origin         *types.Func
	params         []*types.TypeParam
	instances      typeutil.Map
	declaration    *types.Info
	view           *instanceCheck
}

func TypeParamCount(sig *types.Signature) int {
	return sig.RecvTypeParams().Len() + sig.TypeParams().Len()
}

func NewTemplate(d *ast.FuncDecl, fn *types.Func, file *types.Scope, info *types.Info) *Template {
	sig := fn.Signature()
	n := TypeParamCount(sig)
	if n == 0 {
		return nil
	}
	params := make([]*types.TypeParam, 0, n)
	params = slices.AppendSeq(params, sig.RecvTypeParams().TypeParams())
	params = slices.AppendSeq(params, sig.TypeParams().TypeParams())
	return &Template{Decl: d, Origin: fn, file: file, params: params, declaration: info}
}

type Instance struct {
	*Template
	Func *types.Func
	Args []types.Type
}

// A type argument can affect the body without appearing in the signature.
// Tuple identity compares argument types in order and resolves aliases.
func instanceKey(args []types.Type) types.Type {
	if len(args) == 1 {
		return args[0]
	}
	vars := make([]*types.Var, len(args))
	for i, t := range args {
		vars[i] = types.NewVar(token.NoPos, nil, "", t)
	}
	return types.NewTuple(vars...)
}

// Instantiate interns a call by its full type argument list. The boolean
// reports whether the caller must queue a new body for compilation.
func (t *Template) Instantiate(fn *types.Func, inst types.Instance) (*Instance, bool, error) {
	sig := inst.Type.(*types.Signature)
	args := make([]types.Type, 0, len(t.params))
	if r := fn.Signature().Recv(); r != nil {
		// A promoted method expression has the outer receiver. Compile the
		// body against its declared one and let methodTarget adapt the call.
		if sig.Recv() != r {
			sig = types.NewSignatureType(r, nil, nil, sig.Params(), sig.Results(), sig.Variadic())
		}
		recv := types.Unalias(r.Type())
		if p, ok := recv.(*types.Pointer); ok {
			recv = types.Unalias(p.Elem())
		}
		args = slices.AppendSeq(args, recv.(*types.Named).TypeArgs().Types())
	}
	args = slices.AppendSeq(args, inst.TypeArgs.Types())
	if len(args) != len(t.params) {
		return nil, false, fmt.Errorf("missing type arguments for %s", fn.Name())
	}
	key := instanceKey(args)
	if s, ok := t.instances.At(key).(*Instance); ok {
		return s, false, nil
	}
	if inst.TypeArgs.Len() > 0 {
		fn = types.NewFunc(fn.Pos(), fn.Pkg(), fn.Name(), sig)
	}
	s := &Instance{Func: fn, Args: args, Template: t}
	t.instances.Set(key, s)
	return s, true, nil
}

// The position beyond the source files selects the instance scope. Keep
// it under the real package, as go/types uses package identity to check
// positional struct literals with private fields.
func (s *Instance) scope(pos token.Pos) *types.Scope {
	t := s.Template
	pkg := t.Origin.Pkg()
	scope := types.NewScope(pkg.Scope(), pos, pos+1, t.Origin.Name())
	for i, param := range t.params {
		if p := param.Obj(); p.Name() != "_" {
			scope.Insert(types.NewTypeName(p.Pos(), pkg, p.Name(), s.Args[i]))
		}
	}
	for _, name := range t.file.Names() {
		scope.Insert(t.file.Lookup(name))
	}
	return scope
}

// Check the method as a function with an explicit first parameter. Use a
// private receiver type name so blank or shadowed type arguments never need
// to be resolved from the source spelling. Keep the original AST immutable.
func (s *Instance) literal(scope *types.Scope) (*ast.FuncLit, *types.Signature) {
	d := s.Template.Decl
	typ := *d.Type
	typ.TypeParams = nil
	if s.view == nil {
		s.view = newInstanceCheck(d.Body, s.declaration)
		s.declaration = nil
	}
	if s.view.body != d.Body {
		scope.Insert(types.NewTypeName(token.NoPos, s.Func.Pkg(), "$int", types.Typ[types.Int]))
		scope.Insert(types.NewTypeName(token.NoPos, s.Func.Pkg(), "$uintptr", types.Typ[types.Uintptr]))
	}
	lit := &ast.FuncLit{Type: &typ, Body: s.view.body}
	sig := s.Func.Signature()
	recv := sig.Recv()
	if recv == nil {
		return lit, sig
	}

	const name = "$receiver"
	scope.Insert(types.NewTypeName(recv.Pos(), s.Func.Pkg(), name, recv.Type()))
	params := *typ.Params
	params.List = slices.Concat(d.Recv.List, params.List)
	for i, field := range params.List {
		// Method receivers may be unnamed independently of their parameters.
		if i != 0 && len(field.Names) != 0 {
			continue
		}
		f := *field
		if i == 0 {
			f.Type = &ast.Ident{NamePos: field.Type.Pos(), Name: name}
		}
		if len(f.Names) == 0 {
			f.Names = []*ast.Ident{{NamePos: field.Pos(), Name: "_"}}
		}
		params.List[i] = &f
	}
	typ.Params = &params
	args := slices.AppendSeq([]*types.Var{recv}, sig.Params().Variables())
	return lit, types.NewSignatureType(nil, nil, nil, types.NewTuple(args...), sig.Results(), sig.Variadic())
}

// Check builds independent type information for a specialized body.
func (s *Instance) Check(files *token.FileSet) (*types.Info, *types.Signature, error) {
	// Only the temporary child is appended to the outer scope. Restore
	// it even on a failed check so later instances never search old bodies.
	pkg := s.Func.Pkg()
	outer := pkg.Scope()
	saved := *outer
	defer func() { *outer = saved }()
	scope := s.scope(token.Pos(files.Base()))
	lit, expected := s.literal(scope)
	info := typecheck.NewInfo()
	if err := types.CheckExpr(files, pkg, scope.Pos(), lit, info); err != nil {
		return nil, nil, fmt.Errorf("instantiating %s: %v", s.Decl.Name.Name, err)
	}
	s.view.restore(info)
	sig := info.TypeOf(lit).(*types.Signature)
	if !types.Identical(sig, expected) {
		return nil, nil, fmt.Errorf("inconsistent signature for %s", s.Decl.Name.Name)
	}
	return info, sig, nil
}
