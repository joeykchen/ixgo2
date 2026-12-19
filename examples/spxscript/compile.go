// Package spxscript adapts single-sprite SPX scripts to the ixgo2 Go compiler.
package spxscript

import (
	"fmt"
	"go/parser"
	"go/token"
	"reflect"
	"slices"

	"github.com/joeykchen/ixgo2/compiler"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Program contains a compiled script and its event handlers in source order.
type Program struct {
	*ixgo2.Program
	events []Event
}

func (p *Program) Events() []Event { return slices.Clone(p.events) }

// Compile builds a single sprite. Calling waitNextFrame suspends its handler.
// Other commands come from bindings, e.g. "move": sprite.Move__0.
func Compile(filename, source string, bindings ixgo2.Bindings) (*Program, error) {
	src, events, err := Lower(filename, source)
	if err != nil {
		return nil, err
	}
	fs := token.NewFileSet()
	// Resolve local variables before rewriting unqualified property reads.
	file, err := parser.ParseFile(fs, filename, src, 0)
	if err != nil {
		return nil, err
	}
	expandProperties(file, bindings)
	host := ixgo2.Bindings{"waitNextFrame": ixgo2.Yield{}}
	for name, fn := range bindings {
		if name == "waitNextFrame" {
			return nil, fmt.Errorf("duplicate binding %q", name)
		}
		switch f := fn.(type) {
		case func(any, ...float64):
			host[name] = speech(f)
		case func(string, ...float64):
			host[name] = speech(f)
		default:
			host[name] = fn
		}
	}
	program, err := compiler.CompileAST(fs, file, host)
	if err != nil {
		return nil, err
	}
	return &Program{Program: program, events: events}, nil
}

// Speech commands take text or a dynamic value and at most one duration.
func speech[T any](say func(T, ...float64)) ixgo2.Procedure {
	if say == nil {
		return ixgo2.Procedure{}
	}
	return ixgo2.Procedure{
		Signature: reflect.TypeOf(say),
		MaxArgs:   2,
		Invoke: func(args ...any) {
			// An untyped nil passed to an any parameter has no dynamic type.
			message, _ := args[0].(T)
			if len(args) == 1 {
				say(message)
			} else {
				say(message, args[1].(float64))
			}
		},
	}
}
