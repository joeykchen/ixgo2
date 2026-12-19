// Package host demonstrates a small XGo class framework with per-program Go callbacks.
package host

import (
	_ "embed"
	"fmt"
	"go/token"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"testing/fstest"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
)

//go:embed gox.mod
var declarations []byte

func ReadFiles(dir fs.FS) (map[string][]byte, error) {
	return (xgofront.Config{GoxMod: declarations}).ReadFiles(dir)
}

const pipeline = "example.org/pipeline"

// XGo passes the root and the job instances in class-name order. The same
// source defines their contract for the frontend and their entry for the VM.
const contract = `package pipeline
const XGoPackage = true
type Workflow struct{}
type Step struct{}
func XGot_Workflow_Main(w interface{ MainEntry() }, jobs ...interface{ Main() }) {
	w.MainEntry()
	for _, job := range jobs { job.Main() }
}
`

// Host registers methods for a single compilation. Methods must use exported
// Go names. XGo scripts can call Triple as triple, for example.
type Host struct {
	Emit    func(int)
	Methods map[string]func(int) int
}

// Compile builds a reusable program from one main.flow, optional .job classes
// and .xgo helpers. It requires no generated archive or external compiler.
func (h Host) Compile(files map[string][]byte) (*ixgo2.Program, error) {
	if _, ok := files["main.flow"]; !ok {
		return nil, fmt.Errorf("missing main.flow")
	}
	if h.Emit == nil {
		return nil, fmt.Errorf("missing Emit callback")
	}
	var src strings.Builder
	src.WriteString(contract)
	bindings := ixgo2.Bindings{}
	bind := func(name, result string, fn ixgo2.DirectMethod) {
		// A job adds a same-named field to the root. XGo resolves an
		// overload to its concrete Go name before Go selects that field.
		if _, shadowed := files[name+".job"]; shadowed {
			name += "__0"
		}
		fmt.Fprintf(&src, "func (*Workflow) %s(int) %s\n", name, result)
		bindings[pipeline+".(*Workflow)."+name] = fn
	}
	bind("Emit", "", func(c ixgo2.MethodCall) ixgo2.Value {
		h.Emit(c.Arg(0).Int())
		return ixgo2.Value{}
	})
	for _, name := range slices.Sorted(maps.Keys(h.Methods)) {
		fn := h.Methods[name]
		if !token.IsIdentifier(name) || !token.IsExported(name) || fn == nil ||
			name == "Emit" || name == "Main" || name == "MainEntry" || name == "XGo_Init" {
			return nil, fmt.Errorf("invalid workflow method %q", name)
		}
		bind(name, "int", func(c ixgo2.MethodCall) ixgo2.Value {
			return ixgo2.Int(fn(c.Arg(0).Int()))
		})
	}
	pkg := fstest.MapFS{"pipeline.go": &fstest.MapFile{Data: []byte(src.String())}}
	front := xgofront.Config{GoxMod: declarations, Package: "main", SourceDirs: map[string]fs.FS{pipeline: pkg}}
	return (xgo.Host{Frontend: front, Bindings: bindings}).Compile(files)
}

// Run starts an independent workflow with fresh fields and job instances.
func Run(p *ixgo2.Program) error {
	i, err := p.New()
	if err != nil {
		return err
	}
	_, err = i.RunMain()
	return err
}
