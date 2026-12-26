package xgo_test

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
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
var originals []any
func XGot_Workflow_Main(w any, tasks []ITask, extra []IExtra, steps []IStep) {
	for _, t := range tasks { originals = append(originals, t) }
	for _, s := range steps { originals = append(originals, s) }
	w.(interface{Open(...any)}).Open(originals...)
	if len(originals)!=2 {panic("missing work")}
}
func New(names ...string) any {
	if len(names)!=2 || names[0]!="Beta" || names[1]!="Alpha"{panic("wrong work order")}
	return 0
}
func Lookup(raw any, name string) any {
	if name=="Beta" {return 0}
	return 1
}
func Attach(raw, item any) {
	if originals[raw.(int)]!=item { panic("wrong work instance") }
	item.(interface{Main()}).Main()
}
`
	const mod = "xgo 1.8.0\nproject main.flow Workflow example.test/pipeline\nclass *.job Step IStep\nclass *.task Task ITask\nclass *.extra Step IExtra\n"
	h := xgo.Host{Frontend: xgofront.Config{GoxMod: []byte(mod), SourceDirs: map[string]fs.FS{"example.test/pipeline": fstest.MapFS{"p.go": {Data: []byte(api)}}}}}
	h = h.WithLifecycle(xgo.ClassLifecycle{
		Setup: "Open", New: "pipeline.New", Lookup: "pipeline.Lookup", WorkArgs: true,
		Bind: func(xgo.Class) (string, string) { return "pipeline.Attach(raw,s)", "" },
	})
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
