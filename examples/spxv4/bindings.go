package spxv4

import (
	"github.com/goplus/spx/v4"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

type spriteHost struct {
	*spx.SpriteImpl
	game *spx.Game
}

// A nil receiver builds the shared adapter table. A single sprite can use
// ordinary bound functions, preserving direct calls in hot loops.
var sharedBindings = (*spriteHost)(nil).bindings()

func command[Sig any](run func(*spriteHost, ixgo2.CallFrame)) ixgo2.HostSpec {
	return ixgo2.HostFuncWithContext[Sig](func(host any, f ixgo2.CallFrame) { run(host.(*spriteHost), f) })
}

func (h *spriteHost) property(read func(*spriteHost) float64) any {
	if h != nil {
		return func() float64 { return read(h) }
	}
	return command[func() float64](func(h *spriteHost, f ixgo2.CallFrame) { f.SetFloat64(0, read(h)) })
}

func (h *spriteHost) change(run func(*spriteHost, float64)) any {
	if h != nil {
		return func(n float64) { run(h, n) }
	}
	return command[func(float64)](func(h *spriteHost, f ixgo2.CallFrame) { run(h, f.Float64(0)) })
}

func (h *spriteHost) pair(run func(*spriteHost, float64, float64)) any {
	if h != nil {
		return func(x, y float64) { run(h, x, y) }
	}
	return command[func(float64, float64)](func(h *spriteHost, f ixgo2.CallFrame) { run(h, f.Float64(0), f.Float64(1)) })
}

func (h *spriteHost) action(run func(*spriteHost)) any {
	if h != nil {
		return func() { run(h) }
	}
	return command[func()](func(h *spriteHost, _ ixgo2.CallFrame) { run(h) })
}

func (h *spriteHost) named(run func(*spriteHost, string)) any {
	if h != nil {
		return func(name string) { run(h, name) }
	}
	return command[func(string)](func(h *spriteHost, f ixgo2.CallFrame) { run(h, f.String(0)) })
}

func (h *spriteHost) say(text any, seconds ...float64) {
	switch len(seconds) {
	case 0:
		h.Say__0(text)
	case 1:
		h.Say__1(text, seconds[0])
	default:
		panic("say takes at most one duration")
	}
}

func (h *spriteHost) bindings() ixgo2.Bindings {
	var say, touching any
	if h != nil {
		say, touching = h.say, h.Touching__1
	} else {
		say = command[func(any, ...float64)](func(h *spriteHost, f ixgo2.CallFrame) {
			h.say(f.Any(0), ixgo2.HostSlice[float64](f, 1)...)
		})
		touching = command[func(string) bool](func(h *spriteHost, f ixgo2.CallFrame) {
			f.SetBool(0, h.Touching__1(f.String(0)))
		})
	}
	return ixgo2.Bindings{
		"xpos": h.property((*spriteHost).Xpos), "ypos": h.property((*spriteHost).Ypos),
		"heading": h.property((*spriteHost).Heading), "size": h.property((*spriteHost).Size),
		"setXpos": h.change((*spriteHost).SetXpos), "setYpos": h.change((*spriteHost).SetYpos),
		"setXYpos":   h.pair((*spriteHost).SetXYpos),
		"changeXpos": h.change((*spriteHost).ChangeXpos), "changeYpos": h.change((*spriteHost).ChangeYpos),
		"changeXYpos": h.pair((*spriteHost).ChangeXYpos),
		"setSize":     h.change((*spriteHost).SetSize), "changeSize": h.change((*spriteHost).ChangeSize),
		"step": h.change((*spriteHost).Step__0), "move": h.change((*spriteHost).Move__0),
		"turn": h.change((*spriteHost).Turn__0), "turnTo": h.change((*spriteHost).TurnTo__2),
		"setHeading": h.change((*spriteHost).SetHeading),
		"Left":       spx.Left, "Right": spx.Right, "Up": spx.Up, "Down": spx.Down,
		"show": h.action((*spriteHost).Show), "hide": h.action((*spriteHost).Hide),
		"bounceOffEdge": h.action((*spriteHost).BounceOffEdge),
		"touching":      touching, "say": say,
		"Next": nextCostume, "Prev": prevCostume,
		"setCostume": h.named(func(h *spriteHost, name string) {
			switch name {
			case nextCostume:
				h.SetCostume__3(spx.Next)
			case prevCostume:
				h.SetCostume__3(spx.Prev)
			default:
				h.SetCostume__0(name)
			}
		}),
		"playAndWait": h.named((*spriteHost).PlayAndWait), "animateAndWait": h.named((*spriteHost).AnimateAndWait),
		"rand": spx.Rand__0, "randFloat": spx.Rand__1,
		"wait":      h.change(func(h *spriteHost, seconds float64) { h.game.Wait(seconds) }),
		"timer":     h.property(func(h *spriteHost) float64 { return h.game.Timer() }),
		"mouseX":    h.property(func(h *spriteHost) float64 { return h.game.MouseX() }),
		"mouseY":    h.property(func(h *spriteHost) float64 { return h.game.MouseY() }),
		"broadcast": h.named(func(h *spriteHost, message string) { h.game.Broadcast__0(message) }),
	}
}
