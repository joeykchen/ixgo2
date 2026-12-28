package xgo

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"

	"github.com/joeykchen/ixgo2/xgo/dynamic"
)

// XGo already constructs the work objects and calls the framework entry
// in declaration order. Retain that code and bind its arguments directly.
func (l ClassLifecycle) link(file *ast.File, c *Classes, plan *dynamic.ClassPlan) error {
	if plan == nil || !validName(l.Factory) || l.CloneFlag != "" && !validName(l.CloneFlag) {
		return fmt.Errorf("xgo: invalid VM class configuration")
	}
	launch, err := lifecycleLauncher(l.Launch)
	if err != nil {
		return err
	}
	if err := l.launch(c, launch); err != nil {
		return err
	}
	entry := c.Root.project
	if entry == nil {
		return fmt.Errorf("xgo: missing entry for class %s", c.Root.Name)
	}
	works := c.Instances
	if l.WorkArgs {
		if entry.workArgs == nil {
			return fmt.Errorf("xgo: cannot identify work arguments to XGot_%s_Main", c.Root.Base)
		}
		works = entry.workArgs
	}
	class := func(c Class, clone bool) dynamic.Class {
		if clone {
			c.guardClone(l.CloneFlag)
		}
		return dynamic.Class{Name: c.Name, Base: c.Base, MethodOnly: c.methodOnly, CanClone: clone, Fields: l.Fields.selectFields(c, clone)}
	}
	*plan = dynamic.ClassPlan{Root: class(c.Root, false), Works: make([]dynamic.Class, len(works)), Factory: l.Factory, CustomMain: entry.custom, WorkArgs: l.WorkArgs}
	for j, w := range works {
		plan.Works[j] = class(w, l.CloneFlag != "")
	}
	if l.Fields != nil && !l.Fields.SkipGroups {
		plan.Groups = slices.Clone(c.Groups)
	}
	file.Decls = append(file.Decls, classFactory(l.Factory, c.Root))
	return nil
}

// The only extra declaration is the public constructor. Its call to Main
// executes the original XGo assignments, including custom initializers.
func classFactory(name string, root Class) *ast.FuncDecl {
	id := ast.NewIdent
	invoke := func(recv ast.Expr, method string) *ast.CallExpr {
		return &ast.CallExpr{Fun: &ast.SelectorExpr{X: recv, Sel: id(method)}}
	}
	return &ast.FuncDecl{
		Name: id(name),
		Type: &ast.FuncType{Params: &ast.FieldList{}, Results: &ast.FieldList{List: []*ast.Field{{Type: id("any")}}}},
		Body: &ast.BlockStmt{List: []ast.Stmt{
			&ast.AssignStmt{Lhs: []ast.Expr{id("s")}, Tok: token.DEFINE, Rhs: []ast.Expr{&ast.CallExpr{Fun: id("new"), Args: []ast.Expr{id(root.Name)}}}},
			&ast.ExprStmt{X: invoke(id("s"), "Main")},
			&ast.ReturnStmt{Results: []ast.Expr{invoke(&ast.SelectorExpr{X: id("s"), Sel: id(root.Base)}, "XgoNative")}},
		}},
	}
}
