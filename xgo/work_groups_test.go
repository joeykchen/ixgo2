package xgo_test

import (
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
)

func TestProjectWorkGroups(t *testing.T) {
	const api = `
package pipeline
const XGoPackage = true
type Workflow struct{}
type Step struct{}
type Task struct{}
type IStep interface{Main()}
type ITask interface{Main()}
type IExtra interface{Main()}
func (*Workflow) XgoAttach(any){}
func (*Workflow) XgoNative() any{return nil}
func (*Step) XgoAttach(any){}
func (*Task) XgoAttach(any){}
func Mount(root any, works ...any)
func XGot_Workflow_Main(w any, tasks []ITask, extra []IExtra, steps []IStep) {
    var originals []any
    for _, t := range tasks { originals = append(originals,t) }
    for _, s := range steps { originals = append(originals,s) }
    if len(originals)!=2 || len(extra)!=0 {panic("missing work")}
    Mount(w,originals...)
}
`
	const mod = "xgo 1.8.0\nproject main.flow Workflow example.test/pipeline\nclass *.job Step IStep\nclass *.task Task ITask\nclass *.extra Step IExtra\n"
	h := xgo.Host{Frontend: xgofront.Config{GoxMod: []byte(mod), SourceDirs: map[string]fs.FS{"example.test/pipeline": fstest.MapFS{"p.go": {Data: []byte(api)}}}}}
	var registered []any
	model := ixgo2.ClassModel{
		New: func(names ...string) any {
			if !slices.Equal(names, []string{"Beta", "Alpha"}) {
				t.Fatalf("wrong work order: %v", names)
			}
			return "root"
		},
		Lookup: func(_ any, name string) any { return name },
		Register: func(raw any, inst ixgo2.ClassInstance) {
			if raw != "root" {
				registered = append(registered, inst.ScriptObject())
				inst.Run()
			}
		},
	}
	entry := ixgo2.BindClasses(model)
	entry.Invoke = func(f ixgo2.CallFrame) {
		registered = nil
		originals := ixgo2.HostSlice[any](f, 1)
		f.Instance().ClassRuntime().Mount(model, f.Any(0), originals)
		if !slices.Equal(registered, originals) {
			t.Fatal("work arguments replaced or reordered")
		}
	}
	h.Bindings = ixgo2.Bindings{"example.test/pipeline.Mount": entry}
	h = h.WithLifecycle(xgo.ClassLifecycle{Factory: "Build", WorkArgs: true})
	for _, root := range []string{"Custom.flow", "main.flow"} {
		files := map[string][]byte{root: []byte("var total int"), "Alpha.job": []byte("if total!=41 {panic(total)}"), "Beta.task": []byte("total=41")}
		p, plan, err := h.CompileProject(files)
		if err != nil {
			t.Fatal("project work arguments", root, err)
		}
		if !plan.WorkArgs || len(plan.Works) != 2 || plan.Works[0].Name != "Beta" || plan.Works[1].Name != "Alpha" {
			t.Fatalf("unexpected work argument order %+v", plan)
		}
		run(t, p)
		run(t, ixgotest.Rebind(t, p, h.Bindings))
	}
}
