package host_test

import (
	"maps"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

type commandTarget struct {
	calls int
	n     int
	id    int64
	ok    bool
	text  string
	score float64
}

func (s *commandTarget) touch()    { s.calls++ }
func (s *commandTarget) add(n int) { s.n += n }

func TestBindCommand(t *testing.T) {
	const script = `func check(v any) bool {
		reset(v)
		call := touch
		plus := add
		call(v)
		plus(v, -2)
		add(v, 5)
		setid(v, -1<<38)
		setok(v, true)
		write(v, "ok")
		score(v, 1.25)
		return done()
	}
	func run() bool {
		return check(new(int)) && check((*int)(nil)) && check(nil)
	}`
	var want any
	var state *commandTarget
	resolved := 0
	resolve := func(v any) *commandTarget {
		if v != want {
			t.Fatalf("resolver saw %T(%v), frame saw %T(%v)", v, v, want, want)
		}
		resolved++
		return state
	}
	frames := x.Bindings{
		"reset": x.HostFunc[func(any)](func(f x.CallFrame) { want, state, resolved = f.Any(0), new(commandTarget), 0 }),
		"done":  func() bool { return resolved == 7 && *state == (commandTarget{1, 3, -1 << 38, true, "ok", 1.25}) },
		"touch": x.HostFunc[func(any)](func(f x.CallFrame) { resolve(f.Any(0)).touch() }),
		"add":   x.HostFunc[func(any, int)](func(f x.CallFrame) { resolve(f.Any(0)).add(f.Int(1)) }),
		"setid": x.HostFunc[func(any, int64)](func(f x.CallFrame) { resolve(f.Any(0)).id = int64(f.Int(1)) }),
		"setok": x.HostFunc[func(any, bool)](func(f x.CallFrame) { resolve(f.Any(0)).ok = f.Bool(1) }),
		"write": x.HostFunc[func(any, string)](func(f x.CallFrame) { resolve(f.Any(0)).text = f.String(1) }),
		"score": x.HostFunc[func(any, float64)](func(f x.CallFrame) { resolve(f.Any(0)).score = f.Float64(1) }),
	}
	commands := maps.Clone(frames)
	commands["touch"] = x.BindCommand(resolve, (*commandTarget).touch)
	commands["add"] = x.BindCommandArg(resolve, (*commandTarget).add)
	commands["setid"] = x.BindCommandArg(resolve, func(s *commandTarget, v int64) { s.id = v })
	commands["setok"] = x.BindCommandArg(resolve, func(s *commandTarget, v bool) { s.ok = v })
	commands["write"] = x.BindCommandArg(resolve, func(s *commandTarget, v string) { s.text = v })
	commands["score"] = x.BindCommandArg(resolve, func(s *commandTarget, v float64) { s.score = v })
	checkFrameAdapters(t, script, frames, commands)
}

func TestCommandOverrides(t *testing.T) {
	resolve := func(any) *commandTarget { panic("signature only") }
	var n int
	spec := x.HostSpec{
		GoFunc: x.BindCommandArg(resolve, (*commandTarget).add),
		Invoke: func(f x.CallFrame) { n = f.Int(1) },
	}
	p := ixgotest.Compile(t, `func run() { add(nil, 42) }`, x.Bindings{"add": spec})
	ixgotest.Run(t, p, "run")
	if n != 42 {
		t.Fatal(n)
	}
	for _, invalid := range []any{x.BindCommand(nil, (*commandTarget).touch), x.BindCommandArg[*commandTarget, int](resolve, nil)} {
		if _, err := compiler.Compile("main.go", "package main\nfunc run() { _ = invalid }", x.Bindings{"invalid": invalid}); err == nil {
			t.Fatal("accepted nil command or resolver")
		}
	}
}

func BenchmarkBindCommand(b *testing.B) {
	const script = `func run(v any) { for i:=0; i<64; i++ { add(v, 1) } }`
	resolve := func(v any) *commandTarget { return v.(*commandTarget) }
	for name, adapter := range (x.Bindings{
		"Frame":   x.HostFunc[func(any, int)](func(f x.CallFrame) { resolve(f.Any(0)).add(f.Int(1)) }),
		"Command": x.BindCommandArg(resolve, (*commandTarget).add),
	}) {
		b.Run(name, func(b *testing.B) {
			p := ixgotest.Compile(b, script, x.Bindings{"add": adapter})
			target := new(commandTarget)
			f, arg := ixgotest.Func(b, p, "run"), x.Any(target)
			b.ReportAllocs()
			for b.Loop() {
				target.n = 0
				if _, err := f.Call(arg); err != nil || target.n != 64 {
					b.Fatal(target.n, err)
				}
			}
		})
	}
}
