package spxv4

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"weak"

	"github.com/goplus/spx/v4"
	"github.com/joeykchen/ixgo2/examples/spxscript"
	ixgo2 "github.com/joeykchen/ixgo2/runtime"
)

type recorder struct {
	start, click, key, message func()
	keyCode                    spx.Key
	name                       string
	anyKey                     func(spx.Key)
}

func (r *recorder) OnStart(f func())             { r.start = f }
func (r *recorder) OnClick(f func())             { r.click = f }
func (r *recorder) OnKey__0(k spx.Key, f func()) { r.keyCode, r.key = k, f }
func (r *recorder) OnMsg__1(s string, f func())  { r.name, r.message = s, f }
func (r *recorder) OnAnyKey(f func(spx.Key))     { r.anyKey = f }

func compile(t testing.TB, source string, b ixgo2.Bindings) *spxscript.Program {
	t.Helper()
	p, err := spxscript.Compile("Dot.spx", source, b)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Exercise full registration including selector validation for one sprite.
func register(p *spxscript.Program, host any, sink eventSink, nextFrame func() float64, report func(error)) error {
	plan, err := prepareEvents(p)
	if err != nil {
		return err
	}
	return plan.register(host, sink, nextFrame, report)
}

func TestEvents(t *testing.T) {
	var played []float64
	var r recorder
	b := sharedBindings.Clone()
	// Keep the actual SPX size getter and direction constants. Record motion
	// instead of requiring an initialized scene and graphics engine.
	b["move"] = func(v float64) { played = append(played, v) }
	p := compile(t, `var n int
onStart => {
    move size + Right
}
onClick => {
    n++
    before := n
    waitNextFrame
    move float64(before)
}
onKey KeyUp, => { move Up }
onKey KeyAny, => { move Down }
onMsg "left", => { move Left }
`, b)
	frames := 0
	next := func() float64 {
		frames++
		if frames == 1 {
			r.click() // same event while suspended
		}
		return 1.0 / 60
	}
	if err := register(p, &spriteHost{new(spx.SpriteImpl), new(spx.Game)}, &r, next, func(err error) { t.Fatal(err) }); err != nil {
		t.Fatal(err)
	}
	if r.keyCode != spx.KeyUp || r.name != "left" {
		t.Fatalf("wrong dispatch: key=%v message=%q", r.keyCode, r.name)
	}
	r.start()
	r.click()
	r.click()
	r.key()
	r.anyKey(spx.KeyDown)
	r.message()
	if frames != 3 || !slices.Equal(played, []float64{90, 2, 1, 3, 0, 180, -90}) {
		t.Fatalf("frames=%d moves=%v", frames, played)
	}
}

func TestUnknownKeyDoesNotRegister(t *testing.T) {
	var r recorder
	started := false
	p := compile(t, `func init(){start()}
onClick => {}
onKey KeyBogus, => {}
`, ixgo2.Bindings{"start": func() { started = true }})
	if register(p, nil, &r, nil, nil) == nil || started || r.click != nil {
		t.Fatal("expected failure before initialization and registration")
	}
}

func TestSharedEventPlan(t *testing.T) {
	type actor struct {
		recorder
		initial, value int
		err            error
	}
	p := compile(t, `var n = seed()
onClick => { n++; save(n) }
onKey KeyUp, => { n+=10; save(n) }
onMsg "bad", => { panic("bad") }
`, ixgo2.Bindings{
		"seed": ixgo2.HostFuncWithContext[func() int](func(host any, f ixgo2.CallFrame) {
			n := host.(*actor).initial
			if n < 0 {
				panic("init failed")
			}
			f.SetInt(0, n)
		}),
		"save": ixgo2.HostFuncWithContext[func(int)](func(host any, f ixgo2.CallFrame) {
			host.(*actor).value = f.Int(0)
		}),
	})
	plan, err := prepareEvents(p)
	if err != nil {
		t.Fatal(err)
	}
	attach := func(a *actor) error {
		return plan.register(a, a, nil, func(err error) { a.err = err })
	}
	bad := &actor{initial: -1}
	if err := attach(bad); err == nil || bad.click != nil || bad.key != nil || bad.message != nil {
		t.Fatal("registered a handler despite initialization failure")
	}
	for i := range 8 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			a := &actor{initial: i}
			if err := attach(a); err != nil {
				t.Fatal(err)
			}
			if a.keyCode != spx.KeyUp || a.name != "bad" {
				t.Fatal("wrong selector")
			}
			a.click()
			a.message()
			a.key()
			if a.value != i+11 || a.err == nil || !strings.Contains(a.err.Error(), `onMsg "bad"`) {
				t.Fatal(a.value, a.err)
			}
		})
	}
}

func TestHostSignatures(t *testing.T) {
	const script = `onStart => {
    setCostume Next
    setCostume Prev
    setCostume "Next"
    turn rand(-30, 30)
    if touching("Shark") {
        playAndWait "chomp"
    }
    say "One"
    say "Two", 0.5
    setXYpos 0, -40
    turnTo Right
    for {
        changeXpos 2
        if xpos() > 240 {
            setXpos -240
        }
        waitNextFrame
    }
}
onClick => { say "Click!" }
onKey KeySpace, => { broadcast "go" }
onMsg "go", => { say "Go!", 0.5 }
`
	h := &spriteHost{new(spx.SpriteImpl), new(spx.Game)}
	compile(t, script, h.bindings())
	compile(t, script, sharedBindings)
}

func TestBudgetResume(t *testing.T) {
	var moves, frames int
	p := compile(t, `onClick => {
    for i:=0; i<50000; i++ {
        move 1
    }
}`, ixgo2.Bindings{"move": func(float64) { moves++ }})
	var r recorder
	next := func() float64 {
		frames++
		if frames > 100 {
			t.Fatal("handler did not make progress")
		}
		return 1.0 / 60
	}
	if err := register(p, nil, &r, next, func(err error) { t.Fatal(err) }); err != nil {
		t.Fatal(err)
	}
	r.click()
	if frames == 0 || moves != 50000 {
		t.Fatal(frames, moves)
	}
}

func BenchmarkClick(b *testing.B) {
	var r recorder
	p := compile(b, `var clicked int
onClick => { clicked++ }
`, sharedBindings)
	if err := register(p, nil, &r, nil, func(err error) { b.Fatal(err) }); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		r.click()
	}
}

func TestAttachFirst(t *testing.T) {
	game := new(spx.Game)
	report := func(err error) { t.Fatal(err) }
	if err := Attach(nil, game, "Dot.spx", "var n int", report); err == nil {
		t.Fatal("missing sprite")
	}
	if err := Attach(new(spx.SpriteImpl), game, "Dot.spx", "var start = size", report); err != nil {
		t.Fatal(err)
	}
	if tmpl, err := AttachFirst(new(spx.SpriteImpl), game, "Dot.spx", "onKey KeyBogus, => {}", report); err == nil || tmpl != nil {
		t.Fatal("published template despite registration error")
	}
	// Only initialize the script, so no graphics engine is needed. Keeping
	// the template alive must not retain the first receiver.
	first := new(spx.SpriteImpl)
	ref := weak.Make(first)
	tmpl, err := AttachFirst(first, game, "Dot.spx", "var start = size", report)
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	if ref.Value() != nil {
		t.Fatal("shared program retained first sprite")
	}
	if err := tmpl.Attach(new(spx.SpriteImpl), game, report); err != nil {
		t.Fatal(err)
	}
}

// Include the first compilation, any relinking, registration and one
// click per sprite. Each move must reach exactly its own receiver.
func BenchmarkMultiSprite(b *testing.B) {
	for _, count := range []int{1, 10, 100} {
		for _, mode := range []string{"compile", "rebind", "shared"} {
			b.Run(fmt.Sprintf("%d/%s", count, mode), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					clickBatch(b, count, mode)
				}
				// Outside the timer, estimate the live heap of installed handlers.
				// Keep several batches to reduce noise from runtime caches.
				var batches [8][]clickHost
				var start, end runtime.MemStats
				runtime.GC()
				runtime.ReadMemStats(&start)
				for i := range batches {
					batches[i] = clickBatch(b, count, mode)
				}
				runtime.GC()
				runtime.ReadMemStats(&end)
				runtime.KeepAlive(batches)
				b.ReportMetric((float64(end.HeapAlloc)-float64(start.HeapAlloc))/float64(len(batches)), "live-B/batch")
			})
		}
	}
}

type clickHost struct {
	spriteHost
	recorder
	moved float64
}

func clickBatch(b *testing.B, count int, mode string) []clickHost {
	const src = `var n int
onClick => {
    n++
    move float64(n)
}`
	game := new(spx.Game)
	sinks := make([]clickHost, count)
	var p *spxscript.Program
	var saved *spxscript.Template
	if mode == "shared" {
		h := sharedBindings.Clone()
		h["move"] = ixgo2.HostFuncWithContext[func(float64)](func(host any, f ixgo2.CallFrame) {
			host.(*clickHost).moved += f.Float64(0)
		})
		p = compile(b, src, h)
	}
	for j := range sinks {
		s := &sinks[j]
		s.spriteHost = spriteHost{new(spx.SpriteImpl), game}
		var err error
		if mode != "shared" {
			h := s.spriteHost.bindings()
			h["move"] = func(d float64) { s.moved += d }
			if saved == nil {
				p = compile(b, src, h)
				if mode == "rebind" {
					saved, err = p.Template()
				}
			} else {
				p, err = saved.Link(h)
			}
		}
		if err != nil {
			b.Fatal(err)
		}
		if err := register(p, s, &s.recorder, nil, func(err error) { b.Fatal(err) }); err != nil {
			b.Fatal(err)
		}
	}
	for j := range sinks {
		sinks[j].click()
	}
	for j := range sinks {
		if d := sinks[j].moved; d != 1 {
			b.Fatalf("sprite %d moved %v", j, d)
		}
	}
	return sinks
}

// Supply a local SPX checkout to test actual scripts without vendoring them.
func TestSPXSources(t *testing.T) {
	root := os.Getenv("SPX_ROOT")
	if root == "" {
		t.Skip("set SPX_ROOT to a local SPX v4 checkout")
	}
	for _, path := range []string{
		"tutorial/00-Hello/Calf.spx",
		"tutorial/01-Weather/Jaime.spx",
		"tutorial/01-Weather/Kai.spx",
		"tutorial/02-Dragon/Dragon.spx",
		"test/StageMonitor/Monkey.spx",
		"test/TurnHeading/Monkey.spx",
		"test/Measure/Monkey.spx",
	} {
		t.Run(path, func(t *testing.T) {
			src, err := os.ReadFile(filepath.Join(root, path))
			if err != nil {
				t.Fatal(err)
			}
			h := &spriteHost{new(spx.SpriteImpl), new(spx.Game)}
			p, err := spxscript.Compile(path, string(src), h.bindings())
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Events()) == 0 {
				t.Fatal("missing handlers")
			}
			tmpl, err := p.Template()
			if err != nil {
				t.Fatal(err)
			}
			q, err := tmpl.Link(h.bindings())
			if err != nil {
				t.Fatal(err)
			}
			shared, err := spxscript.Compile(path, string(src), sharedBindings)
			if err != nil {
				t.Fatal(err)
			}
			for _, script := range []*spxscript.Program{p, q, shared} {
				if err = register(script, h, new(recorder), nil, nil); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestScriptError(t *testing.T) {
	var r recorder
	var got error
	p := compile(t, `var zero int
onClick => {
    zero = 1 / zero
}`, nil)
	if err := register(p, nil, &r, nil, func(err error) { got = err }); err != nil {
		t.Fatal(err)
	}
	r.click()
	if got == nil || !strings.Contains(got.Error(), "onClick") {
		t.Fatalf("missing event context: %v", got)
	}
}

func TestSchedulerPanic(t *testing.T) {
	sentinel := new(int)
	waits := ixgo2.Bindings{
		"direct": func(float64) { panic(sentinel) },
		"shared": ixgo2.HostFuncWithContext[func(float64)](func(host any, _ ixgo2.CallFrame) { panic(host) }),
	}
	for name, wait := range waits {
		t.Run(name, func(t *testing.T) {
			var r recorder
			p := compile(t, `onStart => { wait 1 }`, ixgo2.Bindings{"wait": wait})
			if err := register(p, sentinel, &r, nil, func(err error) { t.Fatal(err) }); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if v := recover(); v != sentinel {
					t.Errorf("lost scheduler panic: %v", v)
				}
			}()
			r.start()
		})
	}
}

// Replay a complete two-sprite conversation using unmodified local scripts.
type conversation struct {
	recorder
	receivers map[string]func()
}

func (c *conversation) OnMsg__1(name string, f func()) { c.receivers[name] = f }

func TestWeather(t *testing.T) {
	root := os.Getenv("SPX_ROOT")
	if root == "" {
		t.Skip("set SPX_ROOT to a local SPX v4 checkout")
	}
	c := &conversation{receivers: make(map[string]func())}
	var lines, costumes, messages int
	for _, file := range []string{"Jaime.spx", "Kai.spx"} {
		src, err := os.ReadFile(filepath.Join(root, "tutorial/01-Weather", file))
		if err != nil {
			t.Fatal(err)
		}
		b := sharedBindings.Clone()
		b["say"] = func(s string, seconds ...float64) {
			if s == "" || len(seconds) != 1 || seconds[0] <= 0 {
				t.Fatalf("dialogue %q %v", s, seconds)
			}
			lines++
		}
		b["setCostume"] = func(s string) {
			if s != nextCostume {
				t.Fatalf("unknown costume %q", s)
			}
			costumes++
		}
		b["broadcast"] = func(s string) {
			messages++
			if messages > 7 || c.receivers[s] == nil {
				t.Fatalf("unexpected message %q", s)
			}
			c.receivers[s]()
		}
		p, err := spxscript.Compile(file, string(src), b)
		if err != nil {
			t.Fatal(err)
		}
		if err := register(p, nil, c, nil, func(err error) { t.Fatal(err) }); err != nil {
			t.Fatal(err)
		}
	}
	c.start()
	if lines != 17 || costumes != 6 || messages != 7 {
		t.Fatalf("lines=%d costumes=%d messages=%d", lines, costumes, messages)
	}
}

// Drive one collision per frame. The VM and SPX random generator run normally;
// motion, collision detection and sound are replaced by counting callbacks.
func BenchmarkDragonFrame(b *testing.B) {
	root := os.Getenv("SPX_ROOT")
	if root == "" {
		b.Skip("set SPX_ROOT to a local SPX v4 checkout")
	}
	path := filepath.Join(root, "tutorial/02-Dragon/Dragon.spx")
	src, err := os.ReadFile(path)
	if err != nil {
		b.Fatal(err)
	}
	var turns, sounds int
	var distance float64
	host := sharedBindings.Clone()
	host["turn"] = func(angle float64) {
		if angle < -30 || angle > 30 {
			b.Fatalf("invalid turn %f", angle)
		}
		turns++
	}
	host["step"] = func(delta float64) { distance += delta }
	host["touching"] = func(name string) bool { return name == "Shark" }
	host["playAndWait"] = func(name string) {
		if name == "chomp" {
			sounds++
		}
	}
	p, err := spxscript.Compile(path, string(src), host)
	if err != nil {
		b.Fatal(err)
	}
	instance, err := p.New()
	if err != nil {
		b.Fatal(err)
	}
	f, err := instance.Bind(p.Events()[0].Func)
	if err != nil {
		b.Fatal(err)
	}
	f.Budget = handlerBudget
	f.PropagateHostPanics = true
	if _, err = f.Call(); err != ixgo2.ErrYield {
		b.Fatalf("first frame: %v", err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err = f.Resume(); err != ixgo2.ErrYield {
			b.Fatalf("resume: %v", err)
		}
	}
	score, ok := instance.Global("score")
	if !ok || score.Int() != b.N || sounds != b.N || turns != b.N+1 || distance != 5-95*float64(b.N) {
		b.Fatalf("unexpected score, sound or movement after %d frames", b.N)
	}
}
