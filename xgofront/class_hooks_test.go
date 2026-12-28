package xgofront

import (
	"go/token"
	"go/types"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/typecheck"
)

func TestNativeClassHooks(t *testing.T) {
	const path = "example.org/jobs"
	base := Config{
		GoxMod: []byte("xgo 1.8.0\nproject main.plan Plan " + path + "\nclass -embed *.task TaskBase\n"),
		Declarations: map[string]string{path: `package jobs
const XGoPackage = true
type Plan struct{}
type TaskBase struct{}
func (*TaskBase) Assign(int)
type Runner interface{ MainEntry(); RunJob(Task) }
type Task interface{ Main(); Assign(int); Name() string }
func XGot_Plan_Main(p Runner, tasks ...Task)
func Schedule(Task)
`},
	}
	names := []string{"Name"}
	host := base.WithClassHooks(path, "Plan", []string{"RunJob"}, names)
	names[0] = "Assign"
	var cache ExportCache
	files := map[string][]byte{"main.plan": nil, "Batch.task": []byte("assign 3")}
	for range 2 {
		err := cache.WithAST(host, files, func(src *Source) error {
			pkg, err := src.Imports.Import(path)
			if err != nil {
				return err
			}
			scope := pkg.Scope()
			params := scope.Lookup("XGot_Plan_Main").(*types.Func).Signature().Params()
			project := params.At(0).Type().Underlying().(*types.Interface)
			work := params.At(1).Type().(*types.Slice).Elem().Underlying().(*types.Interface)
			if project.NumMethods() != 1 || project.Method(0).Name() != "MainEntry" ||
				work.NumMethods() != 2 || work.Method(0).Name() != "Assign" || work.Method(1).Name() != "Main" {
				t.Fatalf("lost a script requirement: %v, %v", project, work)
			}
			if scope.Lookup("Runner").Type().Underlying().(*types.Interface).NumMethods() != 2 ||
				scope.Lookup("Task").Type().Underlying().(*types.Interface).NumMethods() != 3 {
				t.Fatal("native interfaces changed")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		graph := cache.graph
		again := base.WithClassHooks(path, "Plan", []string{"RunJob"}, []string{"Name"})
		if err := cache.WithAST(again, files, func(*Source) error { return nil }); err != nil || cache.graph != graph {
			t.Fatalf("equivalent hooks could not reuse the graph: %v", err)
		}
		plain := host.WithClassHooks(path, "Plan", nil, nil)
		if err := cache.WithAST(plain, files, func(*Source) error { return nil }); err == nil {
			t.Fatal("a plain host inherited another host's hooks")
		}
	}
	// Only the launcher receives native wrappers. Ordinary calls still
	// require a value that implements the entire named interface.
	files["main.plan"] = []byte("schedule new(Batch)")
	if _, err := host.AST(files); err == nil || !strings.Contains(err.Error(), "jobs.Task") {
		t.Fatalf("an ordinary call lost its Task requirement: %v", err)
	}
	for _, hooks := range [][]string{{"Name", "Name"}, {"Bogus"}, {"Main"}} {
		cfg := base.WithClassHooks(path, "Plan", []string{"RunJob"}, hooks)
		if _, err := cfg.AST(files); err == nil || !strings.Contains(err.Error(), "hooks") {
			t.Errorf("expected an invalid hook error for %q, got %v", hooks, err)
		}
	}
}

func TestClassHooksSharedImporter(t *testing.T) {
	const path = "example.org/jobs"
	const source = `package jobs
const XGoPackage = true
type Plan struct{}
func (*Plan) Add__0(int)
func (*Plan) Add__1(string)
func UsePlan(*Plan)
type TaskBase struct{}
type Runner interface{ MainEntry(); RunJob(Task) }
type Task interface{ Main(); Name() string }
func XGot_Plan_Main(p Runner, tasks ...Task)
`
	files := map[string][]byte{"main.plan": []byte("add 42\nadd \"work\""), "Batch.task": nil}
	for _, first := range []bool{true, false} {
		pkg, _, err := typecheck.Declarations(token.NewFileSet(), path, source)
		if err != nil {
			t.Fatal(err)
		}
		plain := Config{
			GoxMod:   []byte("xgo 1.8.0\nproject main.plan Plan " + path + "\nclass -embed *.task TaskBase\n"),
			Importer: Packages{path: pkg},
		}
		for _, enabled := range []bool{first, !first, first} {
			cfg := plain
			if enabled {
				cfg = cfg.WithClassHooks(path, "Plan", []string{"RunJob"}, []string{"Name"})
			}
			src, err := cfg.AST(files)
			if !enabled {
				if err == nil || !strings.Contains(err.Error(), "jobs.Runner") {
					t.Fatalf("plain project inherited hooks: %v", err)
				}
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			view, err := src.Imports.Import(path)
			if err != nil {
				t.Fatal(err)
			}
			got := types.NewPointer(view.Scope().Lookup("Plan").Type())
			want := pkg.Scope().Lookup("UsePlan").(*types.Func).Signature().Params().At(0).Type()
			if !types.Identical(got, want) {
				t.Fatal("a native parameter lost its project type identity")
			}
		}
	}
}
