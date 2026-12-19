// Command pulse runs an XGo class package on the ordinary Go backend.
package main

import (
	"embed"
	"fmt"
	"io/fs"
	"log"

	ixgo2 "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
	"github.com/joeykchen/ixgo2/xgofront"
)

const pipeline = "example.org/pipeline"

//go:embed gox.mod
var declarations []byte

//go:embed scripts testdata
var files embed.FS

type listeners []func(int) int

// Keep the same proxy source for XGo name resolution and Go compilation.
func (list *listeners) compile() (*ixgo2.Program, error) {
	proxy, err := fs.Sub(files, "testdata")
	if err != nil {
		return nil, err
	}
	cfg := xgofront.Config{GoxMod: declarations, SourceDirs: map[string]fs.FS{pipeline: proxy}}
	scripts, err := fs.Sub(files, "scripts")
	if err != nil {
		return nil, err
	}
	return (xgo.Host{Frontend: cfg, Bindings: list.bindings()}).CompileFS(scripts)
}

func (list *listeners) bindings() ixgo2.Bindings {
	return ixgo2.Bindings{
		pipeline + ".Register": func(cb func(int) int) { *list = append(*list, cb) },
		pipeline + ".(*Workflow).Advance": ixgo2.DirectMethod(func(c ixgo2.MethodCall) ixgo2.Value {
			// Field zero belongs to the embedded Workflow, even on a Meter.
			next := ixgo2.Int(c.Field(0).Int() + c.Arg(0).Int())
			c.SetField(0, next)
			return next
		}),
		pipeline + ".Scale": ixgo2.HostSpec{
			GoFunc: (func(int) int)(nil),
			Effect: ixgo2.EffectPure,
			Invoke: func(c ixgo2.CallFrame) { c.SetInt(0, 3*c.Int(0)) },
		},
	}
}

func start(p *ixgo2.Program) error {
	instance, err := p.New()
	if err != nil {
		return err
	}
	_, err = instance.RunMain()
	return err
}

func main() {
	var handlers listeners
	p, err := handlers.compile()
	if err != nil {
		log.Fatal(err)
	}
	if err := start(p); err != nil {
		log.Fatal(err)
	}
	// Both closures outlive the class entry and share its captured counter.
	for _, key := range []int{1, 2} {
		for _, cb := range handlers {
			fmt.Println(cb(key))
		}
	}
}
