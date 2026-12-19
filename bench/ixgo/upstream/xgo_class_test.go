package upstream

import (
	"fmt"
	"go/ast"
	"go/types"
	"maps"
	"path"
	"testing"

	"github.com/goplus/ixgo/xgobuild"
	"github.com/goplus/mod/modfile"
	"github.com/joeykchen/ixgo2/xgofront"
)

// Read both the class queries and the project declaration from upstream.
func classRegistration(t *testing.T) ([]string, *modfile.Project) {
	t.Helper()
	fields := func(expr ast.Expr) map[string]ast.Expr {
		items := make(map[string]ast.Expr)
		for _, el := range expr.(*ast.CompositeLit).Elts {
			pair := el.(*ast.KeyValueExpr)
			items[types.ExprString(pair.Key)] = pair.Value
		}
		return items
	}
	var names []string
	var project *modfile.Project
	for n := range ast.Preorder(fixtureBlock(t, gshTests, "TestClassKindAndRegister")) {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			continue
		}
		switch types.ExprString(call.Fun) {
		case "ClassKind":
			names = append(names, fixtureString(t, call.Args[0]))
		case "RegisterProject":
			p := fields(call.Args[0].(*ast.UnaryExpr).X)
			project = &modfile.Project{Ext: fixtureString(t, p["Ext"]), Class: fixtureString(t, p["Class"])}
			for _, el := range p["Works"].(*ast.CompositeLit).Elts {
				w := fields(el)
				project.Works = append(project.Works, &modfile.Class{Ext: fixtureString(t, w["Ext"]), Class: fixtureString(t, w["Class"])})
			}
		}
	}
	if len(names) != 4 || project == nil || len(project.Works) != 1 {
		t.Fatal("unexpected class inputs", names, project)
	}
	return names, project
}

func TestReplayXGoClassInfo(t *testing.T) {
	names, project := classRegistration(t)
	match := func(cfg xgofront.Config, name string) {
		t.Helper()
		kind, known := xgobuild.ClassKind(name)
		lambdas, isProject, ok := xgobuild.ClassInfo(name)
		if kind != isProject || known != ok {
			t.Fatal(name, kind, known, isProject, ok)
		}
		got, isProj, err := cfg.ClassInfo(name)
		if err != nil || isProj != kind || (got != nil) != known || got != nil && !maps.Equal(got.AutoLambdas, lambdas) {
			t.Fatal(name, got, isProj, err)
		}
	}
	// The upstream compiler installs default extensions globally. Declare
	// them on this one config only, using the names in the upstream test.
	src := fmt.Sprintf("project *%s Root example/framework\nclass *%s Work\n", path.Ext(names[0]), path.Ext(names[1]))
	defaults := xgofront.Config{GoxMod: []byte(src)}
	for _, name := range names[:3] {
		match(defaults, name)
	}
	// Registration affects the reference test process only.
	xgobuild.RegisterProject(project)
	cfg := xgofront.Config{LookupClass: func(ext string) (*modfile.Project, bool) {
		return project, ext == project.Ext || ext == project.Works[0].Ext
	}}
	for _, name := range []string{names[3], "worker" + project.Works[0].Ext} {
		match(cfg, name)
		if p, _, err := defaults.ClassInfo(name); err != nil || p != nil {
			t.Fatal("registration leaked", name, err)
		}
	}
}
