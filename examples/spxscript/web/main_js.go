//go:build js && wasm

// Command web runs a single SPX event handler on a small canvas host.
package main

import (
	"errors"
	"math"
	"syscall/js"

	"github.com/joeykchen/ixgo2/examples/spxscript"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

type stage struct {
	frame         *ixgo2.Func
	resuming      bool
	x, y, heading float64
	speed, bend   float64
}

func (s *stage) move(steps float64) {
	// SPX uses degrees clockwise from up. This example wraps at the edges.
	sin, cos := math.Sincos(s.heading * math.Pi / 180)
	s.x = math.Remainder(s.x+steps*sin, 480)
	s.y = math.Remainder(s.y+steps*cos, 320)
}

func (s *stage) load(_ js.Value, args []js.Value) any {
	*s = stage{heading: 90}
	p, err := spxscript.Compile("Glider.spx", args[0].String(), ixgo2.Bindings{
		"move":       s.move,
		"turn":       func(v float64) { s.heading = math.Mod(s.heading+v, 360) },
		"setHeading": func(v float64) { s.heading = math.Mod(v, 360) },
		"setXYpos":   func(x, y float64) { s.x, s.y = x, y },
		"speed":      func() float64 { return s.speed },
		"bend":       func() float64 { return s.bend },
	})
	if err != nil {
		return err.Error()
	}
	events := p.Events()
	if len(events) != 1 || events[0].Name != "onStart" || events[0].Key != "" {
		return "此舞台只接收一个 onStart => { ... } 事件。"
	}
	inst, err := p.New()
	if err != nil {
		return err.Error()
	}
	s.frame, err = inst.Bind(events[0].Func)
	if err != nil {
		return err.Error()
	}
	s.frame.Budget = 50000
	return ""
}

func (s *stage) step(_ js.Value, args []js.Value) any {
	if s.frame == nil {
		return "请先运行脚本。"
	}
	s.speed, s.bend = args[0].Float(), args[1].Float()
	var err error
	if s.resuming {
		_, err = s.frame.Resume()
	} else {
		_, err = s.frame.Call()
	}
	s.resuming = errors.Is(err, ixgo2.ErrYield)
	if !s.resuming {
		s.frame = nil
		if errors.Is(err, ixgo2.ErrBudget) {
			return "超出每帧 50,000 条指令的限制。请在循环中加入 waitNextFrame。"
		}
		if err != nil {
			return err.Error()
		}
	}
	return []any{s.x, s.y, s.heading, !s.resuming}
}

func main() {
	s := new(stage)
	js.Global().Set("glider", map[string]any{
		"load": js.FuncOf(s.load),
		"step": js.FuncOf(s.step),
	})
	select {}
}
