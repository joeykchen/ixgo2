// Package spxv4 runs ixgo2 handlers on the SPX v4 script scheduler.
package spxv4

import (
	"errors"
	"fmt"
	"strings"

	"github.com/goplus/spx/v4"
	"github.com/joeykchen/ixgo2/examples/spxscript"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

// Attach compiles one sprite's source and registers its handlers. Call it once
// from Main on an initialized sprite. report runs on the script scheduler.
func Attach(sprite *spx.SpriteImpl, game *spx.Game, filename, source string, report func(error)) error {
	h := &spriteHost{sprite, game}
	_, err := h.compile(filename, source, h.bindings(), report)
	return err
}

// Template shares one compiled program across sprites. The program's
// adapters never capture a sprite, game or event handler.
type Template struct {
	plan *eventPlan
}

// An event plan owns one snapshot of the declarations, without retaining
// the source program's separate copy or any per-sprite state.
type eventPlan struct {
	script *ixgo2.Program
	events []spxscript.Event
	keys   []spx.Key
}

// AttachFirst compiles and attaches the first sprite, returning a template
// for the remaining sprites. No handler is installed if initialization fails.
func AttachFirst(sprite *spx.SpriteImpl, game *spx.Game, filename, source string, report func(error)) (*Template, error) {
	h := &spriteHost{sprite, game}
	return h.compile(filename, source, sharedBindings, report)
}

func (h *spriteHost) compile(filename, source string, bindings ixgo2.Bindings, report func(error)) (*Template, error) {
	if err := h.validate(report); err != nil {
		return nil, err
	}
	p, err := spxscript.Compile(filename, source, bindings)
	if err != nil {
		return nil, err
	}
	plan, err := prepareEvents(p)
	if err != nil {
		return nil, err
	}
	if err := plan.register(h, h.SpriteImpl, h.game.WaitNextFrame, report); err != nil {
		return nil, err
	}
	return &Template{plan: &plan}, nil
}

// Attach initializes fresh globals and event handlers for one sprite.
func (t *Template) Attach(sprite *spx.SpriteImpl, game *spx.Game, report func(error)) error {
	if t == nil || t.plan == nil {
		return errors.New("spxv4: missing template")
	}
	h := &spriteHost{sprite, game}
	if err := h.validate(report); err != nil {
		return err
	}
	return t.plan.register(h, sprite, game.WaitNextFrame, report)
}

func (h *spriteHost) validate(report func(error)) error {
	if h.SpriteImpl == nil || h.game == nil || report == nil {
		return errors.New("spxv4: sprite, game and error reporter are required")
	}
	return nil
}

// Reserve strings outside normal asset filenames for the two costume
// selectors, keeping literal names like "Next" available to the sprite.
const (
	nextCostume   = "\x00spx.Next"
	prevCostume   = "\x00spx.Prev"
	handlerBudget = 50_000
)

type eventSink interface {
	OnStart(func())
	OnClick(func())
	OnMsg__1(spx.MsgName, func())
	OnKey__0(spx.Key, func())
	OnAnyKey(func(spx.Key))
}

func prepareEvents(p *spxscript.Program) (eventPlan, error) {
	events := p.Events()
	// SPX registration is permanent for this sprite. Validate the entire
	// event list before installing any callback or running initializers.
	var keys []spx.Key
	for i, e := range events {
		switch e.Name {
		case "onStart", "onClick":
			if e.Key != "" {
				return eventPlan{}, fmt.Errorf("spxv4: %s takes no selector", e.Name)
			}
		case "onMsg":
			if e.Key == "" {
				return eventPlan{}, errors.New("spxv4: onMsg requires a message name")
			}
		case "onKey":
			if keys == nil {
				keys = make([]spx.Key, len(events))
			}
			keys[i] = spx.KeyFromString(strings.TrimPrefix(e.Key, "Key"))
			if keys[i] == spx.KeyMax {
				return eventPlan{}, fmt.Errorf("spxv4: unknown key %q", e.Key)
			}
		default:
			return eventPlan{}, fmt.Errorf("spxv4: unsupported event %q", e.Name)
		}
	}
	return eventPlan{p.Program, events, keys}, nil
}

func (p *eventPlan) register(host any, sink eventSink, nextFrame func() float64, report func(error)) error {
	instance, err := p.script.NewWithConfig(ixgo2.InstanceConfig{Host: host})
	if err != nil {
		return err
	}
	runner := ixgo2.Runner{
		Instance:            instance,
		Budget:              handlerBudget,
		PropagateHostPanics: true, // SPX can unwind blocking methods to end a script.
		Wait: func(reason error) error {
			if reason == ixgo2.ErrWouldBlock {
				return reason
			}
			nextFrame()
			return nil
		},
	}
	handlers := make([]func(), len(p.events))
	for i := range p.events {
		e := &p.events[i]
		run, err := runner.Bind(e.Func)
		if err != nil {
			return err
		}
		handlers[i] = func() {
			if _, err := run(); err != nil {
				report(fmt.Errorf("spxv4: %s %q: %w", e.Name, e.Key, err))
			}
		}
	}
	for i, e := range p.events {
		callback := handlers[i]
		switch e.Name {
		case "onStart":
			sink.OnStart(callback)
		case "onClick":
			sink.OnClick(callback)
		case "onMsg":
			sink.OnMsg__1(e.Key, callback)
		case "onKey":
			if p.keys[i] == spx.KeyAny {
				sink.OnAnyKey(func(spx.Key) { callback() })
			} else {
				sink.OnKey__0(p.keys[i], callback)
			}
		}
	}
	return nil
}
