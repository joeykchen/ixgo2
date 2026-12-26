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
	return attach(sprite, game, report, sourceLoader(filename, source, nil))
}

// Template attaches one script to additional sprites in the same project.
type Template struct {
	script *spxscript.Template
}

// AttachFirst compiles and attaches the first sprite, returning a template
// for the remaining sprites. No handler is installed if capture fails.
func AttachFirst(sprite *spx.SpriteImpl, game *spx.Game, filename, source string, report func(error)) (*Template, error) {
	var t Template
	if err := attach(sprite, game, report, sourceLoader(filename, source, &t)); err != nil {
		return nil, err
	}
	return &t, nil
}

// Attach links fresh bindings for this sprite and registers its handlers.
func (t *Template) Attach(sprite *spx.SpriteImpl, game *spx.Game, report func(error)) error {
	if t == nil || t.script == nil {
		return errors.New("spxv4: missing template")
	}
	return attach(sprite, game, report, t.script.Link)
}

type loader func(ixgo2.Bindings) (*spxscript.Program, error)

func sourceLoader(filename, source string, save *Template) loader {
	return func(host ixgo2.Bindings) (*spxscript.Program, error) {
		p, err := spxscript.Compile(filename, source, host)
		if err == nil && save != nil {
			save.script, err = p.Template()
		}
		return p, err
	}
}

func attach(sprite *spx.SpriteImpl, game *spx.Game, report func(error), load loader) error {
	if sprite == nil || game == nil || report == nil {
		return errors.New("spxv4: sprite, game and error reporter are required")
	}
	p, err := load(bindings(sprite, game))
	if err != nil {
		return err
	}
	return register(p, sprite, game.WaitNextFrame, report)
}

// Reserve strings outside normal asset filenames for the two costume
// selectors, keeping literal names like "Next" available to the sprite.
const (
	nextCostume   = "\x00spx.Next"
	prevCostume   = "\x00spx.Prev"
	handlerBudget = 50_000
)

// Bind concrete methods once per sprite. The overloaded SPX methods below
// select the supported argument types before the first frame.
func bindings(s *spx.SpriteImpl, g *spx.Game) ixgo2.Bindings {
	return ixgo2.Bindings{
		"xpos": s.Xpos, "ypos": s.Ypos, "heading": s.Heading, "size": s.Size,
		"setXpos": s.SetXpos, "setYpos": s.SetYpos, "setXYpos": s.SetXYpos,
		"changeXpos": s.ChangeXpos, "changeYpos": s.ChangeYpos, "changeXYpos": s.ChangeXYpos,
		"setSize": s.SetSize, "changeSize": s.ChangeSize,
		"step": s.Step__0, "move": s.Move__0,
		"turn": s.Turn__0, "turnTo": s.TurnTo__2, "setHeading": s.SetHeading,
		"Left": spx.Left, "Right": spx.Right, "Up": spx.Up, "Down": spx.Down,
		"show": s.Show, "hide": s.Hide, "bounceOffEdge": s.BounceOffEdge,
		"touching": s.Touching__1,
		"Next":     nextCostume, "Prev": prevCostume,
		"setCostume": func(name string) {
			switch name {
			case nextCostume:
				s.SetCostume__3(spx.Next)
			case prevCostume:
				s.SetCostume__3(spx.Prev)
			default:
				s.SetCostume__0(name)
			}
		},
		"playAndWait": s.PlayAndWait, "animateAndWait": s.AnimateAndWait,
		"rand": spx.Rand__0, "randFloat": spx.Rand__1,
		"say": func(text any, seconds ...float64) {
			if len(seconds) == 0 {
				s.Say__0(text)
			} else {
				s.Say__1(text, seconds[0])
			}
		},
		"wait": g.Wait, "timer": g.Timer,
		"mouseX": g.MouseX, "mouseY": g.MouseY,
		"broadcast": g.Broadcast__0,
	}
}

type eventSink interface {
	OnStart(func())
	OnClick(func())
	OnMsg__1(spx.MsgName, func())
	OnKey__0(spx.Key, func())
	OnAnyKey(func(spx.Key))
}

func register(p *spxscript.Program, sink eventSink, nextFrame func() float64, report func(error)) error {
	events := p.Events()
	// SPX registration is permanent for this sprite. Validate the entire
	// event list before installing any callback or running initializers.
	keys := make([]spx.Key, len(events))
	for i, e := range events {
		switch e.Name {
		case "onStart", "onClick":
			if e.Key != "" {
				return fmt.Errorf("spxv4: %s takes no selector", e.Name)
			}
		case "onMsg":
			if e.Key == "" {
				return errors.New("spxv4: onMsg requires a message name")
			}
		case "onKey":
			keys[i] = spx.KeyFromString(strings.TrimPrefix(e.Key, "Key"))
			if keys[i] == spx.KeyMax {
				return fmt.Errorf("spxv4: unknown key %q", e.Key)
			}
		default:
			return fmt.Errorf("spxv4: unsupported event %q", e.Name)
		}
	}
	instance, err := p.New()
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
	handlers := make([]func(), len(events))
	for i, e := range events {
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
	for i, e := range events {
		callback := handlers[i]
		switch e.Name {
		case "onStart":
			sink.OnStart(callback)
		case "onClick":
			sink.OnClick(callback)
		case "onMsg":
			sink.OnMsg__1(e.Key, callback)
		case "onKey":
			if keys[i] == spx.KeyAny {
				sink.OnAnyKey(func(spx.Key) { callback() })
			} else {
				sink.OnKey__0(keys[i], callback)
			}
		}
	}
	return nil
}
