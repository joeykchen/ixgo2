package xgo

import (
	"fmt"
	"go/ast"
	"go/token"
	"strings"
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

func (l ClassLifecycle) launch(c *Classes, launch ast.Expr) error {
	entry := c.Root.project
	if launch != nil && (entry == nil || !entry.custom) {
		if entry == nil || entry.call == nil {
			return fmt.Errorf("xgo: cannot launch project: expected generated main with new(%s).Main()", c.Root.Name)
		}
		entry.call.Fun = launch
		entry.call.Args = []ast.Expr{&ast.CallExpr{Fun: ast.NewIdent(l.Factory)}}
	}
	return nil
}

func (c Class) guardClone(flagName string) {
	c.GuardInitializer(func(recv *ast.Ident) ast.Expr {
		base := &ast.SelectorExpr{X: recv, Sel: ast.NewIdent(c.Base)}
		flag := &ast.SelectorExpr{X: base, Sel: ast.NewIdent(flagName)}
		return &ast.UnaryExpr{Op: token.NOT, X: flag}
	})
}
