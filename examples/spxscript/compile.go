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
	if err := expandProperties(fs, file, bindings); err != nil {
		return nil, err
	}
	host, err := hostBindings(bindings)
	if err != nil {
		return nil, err
	}
	program, err := compiler.CompileAST(fs, file, host)
	if err != nil {
		return nil, err
	}
	return &Program{Program: program, events: events}, nil
}

// Template preserves the script and event declarations without binding
// them to any one sprite.
type Template struct {
	code   *ixgo2.Template
	events []Event
}

// Template captures a script before or after it has been run.
func (p *Program) Template() (*Template, error) {
	code, err := ixgo2.NewTemplate(p.Program)
	if err != nil {
		return nil, err
	}
	return &Template{code: code, events: p.Events()}, nil
}

// Link uses the original property and constant declarations with fresh
// method receivers. The binding map belongs to the caller.
func (t *Template) Link(bindings ixgo2.Bindings) (*Program, error) {
	host, err := hostBindings(bindings)
	if err != nil {
		return nil, err
	}
	program, err := t.code.Link(ixgo2.LoadOptions{}, host)
	if err != nil {
		return nil, err
	}
	return &Program{Program: program, events: t.events}, nil
}

func hostBindings(bindings ixgo2.Bindings) (ixgo2.Bindings, error) {
	const wait = "waitNextFrame"
	if _, exists := bindings[wait]; exists {
		return nil, fmt.Errorf("duplicate binding %q", wait)
	}
	host := make(ixgo2.Bindings, len(bindings)+1)
	host[wait] = ixgo2.Yield{}
	for name, fn := range bindings {
		switch f := fn.(type) {
		case func(any, ...float64):
			host[name] = speech(f)
		case func(string, ...float64):
			host[name] = speech(f)
		default:
			host[name] = fn
		}
	}
	return host, nil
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
