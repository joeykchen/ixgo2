package gofront

import (
	"go/ast"
	"go/token"
	"go/types"
	"reflect"
	"strconv"

	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/go/types/typeutil"
)

// A valid generic function need not be valid source after substituting
// concrete types. Cache a checking view before folding specialized constants.
// The compiler still emits the original body with its original case order.
type instanceCheck struct {
	body        *ast.BlockStmt
	copies      map[ast.Node]ast.Node
	guards      map[*ast.CaseClause]*ast.Ident
	aliases     map[string]types.Type
	fixedRanges map[ast.Expr]bool
}

// astutil.Cursor.Replace writes to the caller's tree. Instead, copy only
// the parent and the slice being changed, once per path to the root.
func (v *instanceCheck) replace(c *astutil.Cursor, child ast.Node) {
	parent := c.Parent()
	src := reflect.ValueOf(parent).Elem()
	if v.copies[parent] == nil {
		dst := reflect.New(src.Type())
		dst.Elem().Set(src)
		v.copies[parent] = dst.Interface().(ast.Node)
	}
	field := reflect.ValueOf(v.copies[parent]).Elem().FieldByName(c.Name())
	if i := c.Index(); i >= 0 {
		if field.Pointer() == src.FieldByName(c.Name()).Pointer() {
			a := reflect.MakeSlice(field.Type(), field.Len(), field.Len())
			reflect.Copy(a, field)
			field.Set(a)
		}
		field = field.Index(i)
	}
	field.Set(reflect.ValueOf(child))
}

func newInstanceCheck(body *ast.BlockStmt, original *types.Info) *instanceCheck {
	v := &instanceCheck{body: body, copies: make(map[ast.Node]ast.Node)}
	astutil.Apply(body, nil, func(c *astutil.Cursor) bool {
		n := c.Node()
		if n == nil || n == body {
			return true
		}
		m := v.copies[n]
		if m == nil {
			m = n
		}
		switch x := n.(type) {
		case *ast.RangeStmt:
			// Specialization can turn a type parameter into an array or
			// a call such as unsafe.Sizeof(v) into a constant.
			if ConstantArrayLen(original, x.X) {
				if v.fixedRanges == nil {
					v.fixedRanges = make(map[ast.Expr]bool)
				}
				v.fixedRanges[x.X] = true
			}
		case *ast.TypeAssertExpr:
			if x.Type != nil {
				// The assertion may always fail for this type argument.
				a := *m.(*ast.TypeAssertExpr)
				a.X = asAny(a.X)
				m = &a
				v.copies[n] = m
			}
		case *ast.TypeSwitchStmt:
			m = v.typeSwitch(m.(*ast.TypeSwitchStmt), original)
		case *ast.CallExpr:
			m = v.call(x, m.(*ast.CallExpr), original)
		}
		if m != n {
			v.replace(c, m)
		}
		return true
	})
	if b, ok := v.copies[body].(*ast.BlockStmt); ok {
		v.body = b
	}
	return v
}

// Preserve nonconstant operations in the checking view. Conversions and
// unsafe sizes can still emit constants once their users have been checked.
func (v *instanceCheck) call(x, checked *ast.CallExpr, info *types.Info) ast.Expr {
	if len(x.Args) != 1 || info.Types[x].Value != nil {
		return checked
	}
	arg := x.Args[0]
	if info.Types[x.Fun].IsType() {
		if _, ok := types.Unalias(info.TypeOf(x.Fun)).(*types.TypeParam); ok && info.Types[arg].Value != nil {
			return runtimeValue(x.Fun, checked)
		}
		return checked
	}
	fn, ok := typeutil.Callee(info, x).(*types.Builtin)
	if !ok {
		return checked
	}
	if fn.Pkg() == types.Unsafe && info.TypeOf(x) == types.Typ[types.Uintptr] {
		return runtimeValue(v.alias(types.Uintptr), checked)
	}
	if _, ok := types.Unalias(info.TypeOf(arg)).(*types.TypeParam); ok && (fn.Name() == "len" || fn.Name() == "cap") {
		// Even for arrays a generic length query must evaluate its operand.
		// Restore the nonconstant result for the emitter too.
		result := runtimeValue(v.alias(types.Int), checked)
		v.copies[x] = result
		return result
	}
	return checked
}

// Private names remain visible when the body shadows int or uintptr.
func (v *instanceCheck) alias(kind types.BasicKind) ast.Expr {
	if v.aliases == nil {
		v.aliases = make(map[string]types.Type)
	}
	typ := types.Typ[kind]
	name := "$" + typ.Name()
	v.aliases[name] = typ
	return ast.NewIdent(name)
}

// []T{expr}[0] has type T and is never a constant.
func runtimeValue(t, expr ast.Expr) ast.Expr {
	seq := &ast.ArrayType{Lbrack: expr.Pos(), Elt: t}
	lit := &ast.CompositeLit{Type: seq, Elts: []ast.Expr{expr}}
	return &ast.IndexExpr{X: lit, Index: &ast.BasicLit{Kind: token.INT, Value: "0", ValuePos: expr.Pos()}}
}

func asAny(x ast.Expr) ast.Expr {
	return &ast.CallExpr{Fun: &ast.InterfaceType{Interface: x.Pos(), Methods: &ast.FieldList{}}, Args: []ast.Expr{x}}
}

// In the checking view give each non-nil case a distinct integer tag. A single
// non-nil case binds the specified type. All others bind the original
// interface. The enclosing default keeps the guard in its original scope.
func (v *instanceCheck) typeSwitch(s *ast.TypeSwitchStmt, info *types.Info) ast.Stmt {
	var name string
	var guard ast.Expr
	switch a := s.Assign.(type) {
	case *ast.AssignStmt:
		name = a.Lhs[0].(*ast.Ident).Name
		guard = a.Rhs[0]
	case *ast.ExprStmt:
		guard = a.X
	}
	tag := func() ast.Expr { return ast.NewIdent("$tag") }
	use := func(x ast.Expr) ast.Stmt {
		return &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("_")}, Tok: token.ASSIGN, Rhs: []ast.Expr{x}}
	}
	assign := &ast.AssignStmt{Lhs: []ast.Expr{tag()}, Tok: token.DEFINE, Rhs: []ast.Expr{guard}}
	number := func(i int) ast.Expr { return &ast.BasicLit{Kind: token.INT, Value: strconv.Itoa(i), ValuePos: s.Pos()} }
	body := *s.Body
	body.List = nil
	for i, stmt := range s.Body.List {
		cc := stmt.(*ast.CaseClause)
		c := &ast.CaseClause{Case: cc.Case, Colon: cc.Colon}
		if cc.List != nil {
			c.List = []ast.Expr{number(i)}
		}
		var bind *ast.Ident
		if name != "" {
			bind = &ast.Ident{Name: name, NamePos: cc.Case}
			if v.guards == nil {
				v.guards = make(map[*ast.CaseClause]*ast.Ident)
			}
			v.guards[cc] = bind
		}
		narrow := false
		for _, typ := range cc.List {
			if info.Types[typ].IsNil() {
				c.List[0] = typ
				continue
			}
			id := ast.NewIdent("_")
			if len(cc.List) == 1 && bind != nil {
				id = bind
				narrow = true
			}
			spec := &ast.ValueSpec{Names: []*ast.Ident{id}, Type: typ}
			c.Body = append(c.Body, &ast.DeclStmt{Decl: &ast.GenDecl{Tok: token.VAR, Specs: []ast.Spec{spec}}})
		}
		if bind != nil {
			if !narrow {
				c.Body = append(c.Body, &ast.AssignStmt{Lhs: []ast.Expr{bind}, Tok: token.DEFINE, Rhs: []ast.Expr{tag()}})
			}
			c.Body = append(c.Body, use(ast.NewIdent(name)))
		}
		c.Body = append(c.Body, cc.Body...)
		body.List = append(body.List, c)
	}
	inner := &ast.SwitchStmt{Switch: s.Switch, Tag: asAny(tag()), Body: &body}
	def := &ast.CaseClause{Case: s.Pos(), Body: []ast.Stmt{inner}}
	return &ast.TypeSwitchStmt{Switch: s.Switch, Init: s.Init, Assign: assign, Body: &ast.BlockStmt{Lbrace: body.Lbrace, Rbrace: body.Rbrace, List: []ast.Stmt{def}}}
}

func (v *instanceCheck) restore(info *types.Info) {
	for cc, id := range v.guards {
		info.Implicits[cc] = info.Defs[id]
	}
	for n, m := range v.copies {
		if t := info.Scopes[m]; t != nil {
			info.Scopes[n] = t
		}
		if t := info.Implicits[m]; t != nil {
			info.Implicits[n] = t
		}
		if e, ok := n.(ast.Expr); ok {
			info.Types[e] = info.Types[m.(ast.Expr)]
			if s, ok := e.(*ast.SelectorExpr); ok {
				info.Selections[s] = info.Selections[m.(*ast.SelectorExpr)]
			}
		}
	}
}
