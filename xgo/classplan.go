package xgo

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"

	"github.com/joeykchen/ixgo2/xgo/dynamic"
)

func validName(name string) bool { return name != "_" && token.IsIdentifier(name) }

// ClassLifecycle configures a class plan linked to the native host.
type ClassLifecycle struct {
	Factory   string // Name of the script constructor.
	Launch    string // Optional launcher for projects with a generated main.
	WorkArgs  bool   // Use the work arguments of XGot_*_Main.
	CloneFlag string // Optional field guarding clone initializers.
	Fields    *ClassFields
}

func lifecycleLauncher(value string) (ast.Expr, error) {
	if value == "" {
		return nil, nil
	}
	name, method, qualified := strings.Cut(value, ".")
	if !validName(name) || qualified && !validName(method) {
		return nil, fmt.Errorf("xgo: invalid project launcher %q", value)
	}
	launch := ast.Expr(ast.NewIdent(name))
	if qualified {
		launch = &ast.SelectorExpr{X: launch, Sel: ast.NewIdent(method)}
	}
	return launch, nil
}

// XGo already constructs the work objects and calls the framework entry
// in declaration order. Retain that code and bind its arguments directly.
func (l ClassLifecycle) link(file *ast.File, c *Classes) (*dynamic.ClassPlan, error) {
	if !validName(l.Factory) || l.CloneFlag != "" && !validName(l.CloneFlag) {
		return nil, fmt.Errorf("xgo: invalid VM class configuration")
	}
	entry := c.Root.project
	if entry == nil {
		return nil, fmt.Errorf("xgo: missing entry for class %s", c.Root.Name)
	}
	launch, err := lifecycleLauncher(l.Launch)
	if err != nil {
		return nil, err
	}
	if launch != nil && !entry.custom {
		if entry.call == nil {
			return nil, fmt.Errorf("xgo: cannot launch project: expected generated main with new(%s).Main()", c.Root.Name)
		}
		entry.call.Fun = launch
		entry.call.Args = []ast.Expr{&ast.CallExpr{Fun: ast.NewIdent(l.Factory)}}
	}
	works := c.Instances
	if l.WorkArgs {
		if entry.workArgs == nil {
			return nil, fmt.Errorf("xgo: cannot identify work arguments to XGot_%s_Main", c.Root.Base)
		}
		works = entry.workArgs
	}
	class := func(c Class, clone bool) dynamic.Class {
		if clone {
			c.guardClone(l.CloneFlag)
		}
		return dynamic.Class{Name: c.Name, Base: c.Base, MethodOnly: c.methodOnly, CanClone: clone, Fields: l.Fields.selectFields(c, clone)}
	}
	plan := &dynamic.ClassPlan{Root: class(c.Root, false), Works: make([]dynamic.Class, len(works)), Factory: l.Factory, CustomMain: entry.custom, WorkArgs: l.WorkArgs}
	for j, w := range works {
		plan.Works[j] = class(w, l.CloneFlag != "")
	}
	if l.Fields != nil && !l.Fields.SkipGroups {
		plan.Groups = slices.Clone(c.Groups)
	}
	file.Decls = append(file.Decls, classFactory(l.Factory, c.Root))
	return plan, nil
}

func (c Class) guardClone(flagName string) {
	c.GuardInitializer(func(recv *ast.Ident) ast.Expr {
		base := &ast.SelectorExpr{X: recv, Sel: ast.NewIdent(c.Base)}
		flag := &ast.SelectorExpr{X: base, Sel: ast.NewIdent(flagName)}
		return &ast.UnaryExpr{Op: token.NOT, X: flag}
	})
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
