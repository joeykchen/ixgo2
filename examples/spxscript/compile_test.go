package spxscript_test

import (
	"reflect"
	"testing"

	"github.com/joeykchen/ixgo2/examples/spxscript"
	x "github.com/joeykchen/ixgo2/runtime"
)

func newInstance(t testing.TB, p *spxscript.Program) *x.Instance {
	t.Helper()
	inst, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	return inst
}
func bind(t testing.TB, inst *x.Instance, name string) *x.Func {
	t.Helper()
	fn, err := inst.Bind(name)
	if err != nil {
		t.Fatal(err)
	}
	return fn
}
func call(t testing.TB, f *x.Func, args ...x.Value) x.Value {
	t.Helper()
	v, err := f.Call(args...)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestHostAndYield(t *testing.T) {
	var trace []string
	p, err := spxscript.Compile("actor.spx", `var x float64
func stepTwice(n float64) float64 {
    x += n
    say "moving"
    waitNextFrame
    x += n
    return x
}
onStart => {
    setXYpos stepTwice(3), 7
    waitNextFrame
    say "done", 0.5
}
onKey KeyUp, => { x += 10 }`, x.Bindings{
		"say": func(s string, secs ...float64) {
			trace = append(trace, s)
			if s == "done" && !reflect.DeepEqual(secs, []float64{0.5}) {
				t.Fatal(secs)
			}
		},
		"setXYpos": func(a, b float64) {
			if a != 16 || b != 7 {
				t.Fatal(a, b)
			}
			trace = append(trace, "position")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	i := newInstance(t, p)
	events := p.Events()
	if len(events) != 2 || events[1].Key != "KeyUp" {
		t.Fatal(events)
	}
	a, k := bind(t, i, events[0].Func), bind(t, i, events[1].Func)
	if _, err = a.Call(); err != x.ErrYield {
		t.Fatal(err)
	}
	call(t, k)
	if _, err = a.Resume(); err != x.ErrYield {
		t.Fatal(err)
	}
	if _, err = a.Resume(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(trace, []string{"moving", "position", "done"}) {
		t.Fatal(trace)
	}
}

func TestSPXGetters(t *testing.T) {
	var got []any
	p, err := spxscript.Compile("dot.spx", `func local(heading float64)float64{return heading}
 onStart => {
  if heading == 5 {
   say heading, 1.0
   say heading()
  }
  heading := 17
  say heading
  say local(21)
 }`, x.Bindings{"heading": func() float64 { return 5 }, "say": func(v any, d ...float64) { got = append(got, v) }})
	if err != nil {
		t.Fatal(err)
	}
	call(t, bind(t, newInstance(t, p), p.Events()[0].Func))
	if !reflect.DeepEqual(got, []any{5.0, 5.0, 17, 21.0}) {
		t.Fatal(got)
	}
}

func TestBindingIsolation(t *testing.T) {
	b := x.Bindings{"say": func(any, ...float64) {}}
	p, err := spxscript.Compile("actor.spx", `onClick => {say 2, 0.5}`, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 1 {
		t.Fatal("injected implicit names into host bindings")
	}
	p.Events()[0].Name = "changed"
	if p.Events()[0].Name != "onClick" {
		t.Fatal("events mutated")
	}
	if _, err = spxscript.Compile("actor.spx", `onClick => {say 2,0.5,1}`, b); err == nil {
		t.Fatal("accepted two durations")
	}
	b["waitNextFrame"] = func() {}
	if _, err = spxscript.Compile("actor.spx", "onClick => {}", b); err == nil {
		t.Fatal("accepted redefinition")
	}
}

func TestTemplateEvents(t *testing.T) {
	p, err := spxscript.Compile("Dot.spx", `var clicks int
onClick => {
    clicks++
    waitNextFrame
    say clicks + score, 0.5
}`, x.Bindings{
		"score": func() int { panic("original getter") },
		"say":   func(any, ...float64) { panic("original method") },
	})
	if err != nil {
		t.Fatal(err)
	}
	tmpl, err := p.Template()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tmpl.Link(x.Bindings{"waitNextFrame": x.Yield{}}); err == nil {
		t.Fatal("accepted duplicate binding")
	}
	for n := range 2 {
		var said int
		b := x.Bindings{
			"score": func() int { return n },
			"say": func(v any, d ...float64) {
				if len(d) != 1 || d[0] != 0.5 {
					t.Fatal("duration", d)
				}
				said = v.(int)
			},
		}
		q, err := tmpl.Link(b)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(p.Events(), q.Events()) || len(b) != 2 {
			t.Fatal("changed events or bindings")
		}
		fn := bind(t, newInstance(t, q), q.Events()[0].Func)
		if _, err = fn.Call(); err != x.ErrYield {
			t.Fatal(err)
		}
		if _, err = fn.Resume(); err != nil || said != n+1 {
			t.Fatal(said, err)
		}
	}
}
