package compiler

import (
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/joeykchen/ixgo2/bench/workload"
	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/ixgotest/frames"
)

func TestScalarFrames(t *testing.T) {
	for name, src := range map[string]string{"Tick": workload.Tick, "Numeric": workload.Numeric, "Host": workload.Host} {
		t.Run(name, func(t *testing.T) {
			p, q := hostPrograms(t, "frame.go", src, workload.Bindings())
			for _, prog := range []*engine.Program{p, q} {
				frame := bindProgram(t, prog)("Frame")
				state := engine.State(frame)
				plan := prog.ExplainPlan()[state.Entry.ID]
				if plan.Frame != "word" || plan.SlotReason != "" || state.Regs != nil ||
					len(state.Words) != state.Entry.Size || unsafe.Sizeof(state.Words[0]) != 8 {
					t.Fatalf("plan %+v, slots=%d words=%d frame size=%d", plan, len(state.Regs), len(state.Words), state.Entry.Size)
				}
				checkPlanAllocations(t, name, func(n int) {
					if _, err := frame.Call(engine.Int(n)); err != nil {
						t.Fatal(err)
					}
				})
			}
		})
	}
}

func TestScalarAndMixedExecution(t *testing.T) {
	const src = `package main
 var counter int
 func leaf(x float64,n int,b bool) float64 {
   counter += n
   if b { observe(x,n) }
   pause()
   return x
 }
 func nested(x float64,n int,b bool) float64 {return leaf(x,n,b)}
 func pair()(int,bool){return 3,true}
 func procedure(){save(1)}
 func mixed(x string)bool{return x=="hello"}
 `
	observed := 0
	p, err := Compile("scalar.go", src, engine.Bindings{
		"pause": engine.Yield{},
		"save":  engine.Procedure{Signature: reflect.TypeFor[func(int)](), Invoke: func(...any) {}},
		"observe": func(x float64, n int) bool {
			observed++
			if !math.Signbit(x) || n != -17 {
				t.Fatalf("arguments %v, %v", x, n)
			}
			return true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	bind := bindProgram(t, p)
	leaf := bind("leaf")
	for _, fn := range []*engine.Func{leaf, bind("nested"), bind("pair"), bind("procedure"), bind("mixed")} {
		name := engine.State(fn).Entry.Name
		if (engine.State(fn).Words != nil) != (name == "leaf" || name == "nested" || name == "pair") {
			t.Fatalf("%s scalar frame=%t", name, engine.State(fn).Words != nil)
		}
		if name != "leaf" && name != "nested" {
			continue
		}
		fn.Budget = 1
		observed = 0
		negativeZero := math.Copysign(0, -1)
		got, err := fn.Call(engine.Float(negativeZero), engine.Int(-17), engine.Bool(true))
		yields := 0
		for steps := 0; (err == engine.ErrBudget || err == engine.ErrYield) && steps < 100; steps++ {
			if err == engine.ErrYield {
				yields++
			}
			got, err = fn.Resume()
		}
		if err != nil || !math.Signbit(got.Float()) || observed != 1 || yields != 1 {
			t.Fatalf("%s result %v, %v, calls=%d yields=%d", name, got, err, observed, yields)
		}
	}
	if n, ok := engine.State(leaf).Instance.Global("counter"); !ok || n.Int() != -34 {
		t.Fatalf("counter %v", n)
	}
}

func TestScalarCallChain(t *testing.T) {
	const src = `package main
 func Root(n int) (int, int) {
   if n < 0 {return Left(-n)}
   return Right(n)
 }
 func Left(n int) (int,int){a:=first(n);return a-7, a+11}
 func Right(n int)(int,int){return second(n, 37), n-5}
 func first(n int)int{if n==0{return 5};return second(n-1, 3)+11}
 func second(n,x int)int{if n==0{return x+17};return first(n-1)-x}
 `
	// Siblings at the same depth have different sizes and literal slots.
	for _, prog := range programVariants(t, src) {
		// Only the mutually recursive pair has a fixed callee. Root
		// branches to different targets and cannot reuse a word window.
		first, second := compiledFunc(prog, "first"), compiledFunc(prog, "second")
		if first.WordNext != second || second.WordNext != first || compiledFunc(prog, "Root").WordNext != nil {
			t.Fatal("incorrect scalar call targets")
		}
		fn := bindProgram(t, prog)("Root")
		ref := frames.Mixed(t, fn)
		for _, budget := range []int{engine.DefaultBudget, 1, 7} {
			for _, arg := range []int{0, 5, -4, 7, -3, -6, 2, -1, 0} {
				got, e := invokeGoParity(fn, budget, engine.Int(arg))
				want, err := invokeGoParity(ref, budget, engine.Int(arg))
				if e != nil || err != nil || !reflect.DeepEqual(got.Interface(), want.Interface()) {
					t.Fatalf("budget=%d arg=%d got=%v %v want=%v %v", budget, arg, got.Interface(), e, want.Interface(), err)
				}
			}
		}
		fn.Budget = 17
		if _, err := fn.Call(engine.Int(100)); err != engine.ErrBudget || len(fn.Stack()) < 3 {
			t.Fatal(err)
		}
		if err := fn.Cancel(); err != nil {
			t.Fatal(err)
		}
		fn.Budget = engine.DefaultBudget
		if _, err := fn.Call(engine.Int(-engine.DefaultMaxCallFrames)); err == nil || !strings.Contains(err.Error(), "stack limit") {
			t.Fatal(err)
		}
		if v, e := invokeGoParity(fn, 1, engine.Int(-1)); e != nil || !reflect.DeepEqual(v.Interface(), []any{24, 42}) {
			t.Fatal(v, e)
		}
	}
}

func TestScalarLeafProjections(t *testing.T) {
	const src = `package main
	func weighted(x int) int { return x*x - 7*x + 2 }
	func scale(x, y float64) float64 { return (x+y)*2.5-x }
	func offset() int { return 4 }
	func run(n int) float64 {
		sum := 0.0
		for i:=0; i<n; i++ {
			sum += scale(float64(weighted(i)), float64(offset()))
		}
		return sum
	}`
	for _, p := range programVariants(t, src) {
		fn := bindProgram(t, p)("run")
		state := engine.State(fn)
		n := engine.Int(3)
		if v, err := fn.Call(n); err != nil || v.Float() != 15 {
			t.Fatal(v, err)
		}
		if len(state.Words) != state.Entry.Size {
			t.Fatal("unexpected child register window")
		}
		ref := frames.Mixed(t, fn)
		var trace leafTrace
		for budget := 1; budget <= 32; budget++ {
			got, want := trace.run(fn, budget, n), trace.run(ref, budget, n)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("budget=%d: %+v, want %+v", budget, got, want)
			}
		}
		var entries, steps int
		state.Instance.SetFuncHookFor([]string{"weighted"}, func(engine.DebugInfo) { entries++ }, nil)
		if v, err := invokeGoParity(fn, engine.DefaultBudget, n); err != nil || v.Float() != 15 || entries != 3 {
			t.Fatalf("got %v, %v, entries=%d", v, err, entries)
		}
		state.Instance.SetDebug(func(d engine.DebugInfo) {
			if d.Function == "scale" {
				steps++
			}
		})
		if _, err := fn.Call(n); err != nil || steps != 3*int(compiledFunc(p, "scale").BodyEnd) {
			t.Fatalf("steps=%d: %v", steps, err)
		}
	}
}

func TestScalarLeafStackLimit(t *testing.T) {
	const src = `package main
	func inc(x int) int { return x+1 }
	func walk(n int) int {
		if n > 0 { return walk(n-1) }
		return inc(n)
	}`
	for _, p := range programVariants(t, src) {
		fn := bindProgram(t, p)("walk")
		if v, err := fn.Call(engine.Int(engine.DefaultMaxCallFrames - 2)); err != nil || v.Int() != 1 {
			t.Fatal(v, err)
		}
		if _, err := fn.Call(engine.Int(engine.DefaultMaxCallFrames - 1)); err == nil || !strings.Contains(err.Error(), "stack limit") {
			t.Fatalf("projected a call beyond the last frame: %v", err)
		}
	}
}

func TestExplainPlan(t *testing.T) {
	const src = `package main
	func square(n int) int { return n*n }
	func update(n int) int { n++; return n }
	func root(n int) int { return mid(n) }
	func mid(n int) int { if n > 0 { return root(n-1) }; return end(n) }
	func end(n int) int { return see(n) }
	`
	p, err := Compile("plan.go", src, engine.Bindings{
		"see": engine.HostFunc[func(int) int](func(c engine.CallFrame) { c.SetInt(0, c.Int(0)) }),
	})
	if err != nil {
		t.Fatal(err)
	}
	plans, names := p.ExplainPlan(), engine.CodeOf(p).Names
	if f := plans[names["square"]]; f.Position.Filename != "plan.go" || f.Frame != "word" || f.FastPath != "leaf" || f.LeafReason != "" {
		t.Fatalf("square: %+v", f)
	}
	if f := plans[names["update"]]; f.FastPath != "" || !strings.Contains(f.LeafReason, "multiple writes to r0") {
		t.Fatalf("update: %+v", f)
	}
	for name, reason := range map[string]string{"root": "calls mid", "mid": "calls end", "end": "no word adapter for see"} {
		if f := plans[names[name]]; f.Name != name || f.Frame != "slot" || f.SlotReason != reason {
			t.Fatalf("%s: %+v", name, f)
		}
	}
	if f := plans[names["end"]]; f.FastPath != "host-leaf" || f.DirectHosts != 1 {
		t.Fatalf("end: %+v", f)
	}

	// Relinking with a word adapter re-enables the entire recursive component.
	q := relinkHostProgram(t, p, engine.Bindings{"see": func(n int) int { return n + 7 }})
	root := bindProgram(t, q)("root")
	checkPlanAllocations(t, "relinked word recursion", func(n int) {
		if v, e := root.Call(engine.Int(n)); e != nil || v.Int() != 7 {
			t.Fatal(v, e)
		}
	})
	for _, f := range q.ExplainPlan() {
		if f.Frame != "word" || f.SlotReason != "" || f.DirectHosts != 0 {
			t.Fatalf("relinked: %+v", f)
		}
	}
}

const guardedNumbers = `package main
	import "fmt"
	func square(n int) int {
		if n < 0 { panic(fmt.Errorf("bad argument %d", n)) }
		return n*n
	}
	func root(n int) int { return square(n) }
	func loop(n int) int { s:=0; for i:=0; i<n; i++ { s+=square(i) }; return s }
	func sum(n int) int {
		if n < 0 { panic(fmt.Errorf("bad argument %d", n)) }
		s:=0; for i:=0; i<n; i++ { s+=i*i }; return s
	}
	func frame(n int) int { return sum(n) }
`

func BenchmarkScalarPanicGuard(b *testing.B) {
	p, err := Compile("guard.go", guardedNumbers, nil)
	if err != nil {
		b.Fatal(err)
	}
	bind := bindProgram(b, p)
	for _, name := range []string{"frame", "loop"} {
		f := bind(name)
		for _, layout := range []string{"word", "slot"} {
			b.Run(name+"/"+layout, func(b *testing.B) {
				fn := f
				if layout == "slot" {
					fn = frames.Mixed(b, f)
				}
				n := engine.Int(1000)
				b.ReportAllocs()
				for b.Loop() {
					if v, err := fn.Call(n); err != nil || v.Int() != 332833500 {
						b.Fatal(v, err)
					}
				}
			})
		}
	}
}

func TestScalarPanicGuard(t *testing.T) {
	const src = guardedNumbers + `
	func literal(n int) int { if n < 0 { panic("negative") }; return n }
	func late(n int) int { n++; if n < 0 { panic(n) }; return n }
	func rejoin(n int) int { if n < 0 { fmt.Errorf("negative") }; return n }
	func revisit(n int) int { top: if n < 0 { panic(n) }; if n > 0 { n--; goto top }; return n }
	`
	for _, p := range programVariants(t, src) {
		plans, names := p.ExplainPlan(), engine.CodeOf(p).Names
		for _, name := range []string{"root", "square", "literal", "late", "rejoin", "revisit"} {
			d := plans[names[name]]
			guard := name == "square" || name == "literal"
			if (d.EntryGuard == "panic") != guard || (d.Frame == "word") != (guard || name == "root") {
				t.Fatalf("%s: %+v", name, d)
			}
		}
		if d := plans[names["revisit"]]; !strings.Contains(d.SlotReason, "jump into entry guard") {
			t.Fatalf("revisit: %+v", d)
		}
		bind := bindProgram(t, p)
		for name, msg := range map[string]string{"root": "bad argument -3", "literal": "negative"} {
			f := bind(name)
			ref := frames.Mixed(t, f)
			engine.State(f).Instance.SetUnhandledPanic(func(engine.PanicError) {})
			for _, budget := range []int{1, 2, engine.DefaultBudget} {
				for _, n := range []int{3, -3, 5} {
					got, steps, err := frames.Invoke(f, budget, engine.Int(n))
					want, count, other := frames.Invoke(ref, budget, engine.Int(n))
					if steps != count || !reflect.DeepEqual(got, want) || !reflect.DeepEqual(err, other) {
						t.Fatalf("%s(%d) budget=%d: %v %d %v, want %v %d %v", name, n, budget, got, steps, err, want, count, other)
					}
					if n < 0 {
						if fault, ok := err.(*engine.PanicError); !ok || fault.Message() != msg {
							t.Fatal(name, err)
						}
					} else if err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		// Stop after constructing the error, before panic consumes it.
		f := bind("square")
		f.Budget = 2
		if _, err := f.Call(engine.Int(-1)); err != engine.ErrBudget || len(engine.State(f).Regs) == 0 {
			t.Fatal(err)
		}
		if err := f.Cancel(); err != nil || engine.State(f).Regs != nil {
			t.Fatal(err)
		}
		f.Budget = engine.DefaultBudget
		if v, err := f.Call(engine.Int(5)); err != nil || v.Int() != 25 {
			t.Fatal(v, err)
		}
		loop := bind("loop")
		checkPlanAllocations(t, "successful guard", func(n int) {
			if v, err := loop.Call(engine.Int(n)); err != nil || v.Int() != n*(n-1)*(2*n-1)/6 || engine.State(loop).Regs != nil {
				t.Fatal(v, err)
			}
		})
	}
}

// A host with effects must run exactly once even when every instruction
// suspends. Both fault sites must be observable at the original PC.
func TestScalarGuardHost(t *testing.T) {
	calls := 0
	p, err := Compile("guard.go", `package main
	func run(n int) int {
		if n<0 {
			panic(reason(n))
		}
		return n
	}`, engine.Bindings{"reason": engine.HostFunc[func(int) string](func(c engine.CallFrame) {
		calls++
		if c.Int(0) == -2 {
			panic("host")
		}
		c.SetString(0, "script")
	})})
	if err != nil {
		t.Fatal(err)
	}
	f := bindProgram(t, p)("run")
	ref := frames.Mixed(t, f)
	var trace []uintptr
	engine.State(f).Instance.SetDebug(func(d engine.DebugInfo) { trace = append(trace, d.PC) })
	for n, want := range map[int]string{-1: "script", -2: "host"} {
		var pcs []uintptr
		for _, fn := range []*engine.Func{ref, f} {
			calls, trace = 0, nil
			_, _, err := frames.Invoke(fn, 1, engine.Int(n))
			if fault, ok := err.(*engine.PanicError); !ok || fault.Message() != want || calls != 1 {
				t.Fatal(n, calls, err)
			}
			if len(trace) == 0 || pcs != nil && !reflect.DeepEqual(trace, pcs) {
				t.Fatal(n, trace, pcs)
			}
			pcs = trace
		}
	}
}

const guardedReport = `package main
	func square(x int) int {
		if x < 0 { report("negative") }
		return x*x
	}
	func loop(n, offset int) int {
		s := 0
		for i:=0; i<n; i++ { s += square(i-offset) }
		return s
	}
`

// Compare no calls, one call and a call on every iteration.
func BenchmarkScalarEntryReport(b *testing.B) {
	count := 0
	log := engine.HostFunc[func(string)](func(engine.CallFrame) { count++ })
	p, err := Compile("report.go", guardedReport, engine.Bindings{"report": log})
	if err != nil {
		b.Fatal(err)
	}
	f := bindProgram(b, p)("loop")
	for _, tc := range []struct {
		name   string
		offset int
	}{{"none", 0}, {"one", 1}, {"all", 1000}} {
		want := 0
		for i := range 1000 {
			want += (i - tc.offset) * (i - tc.offset)
		}
		for _, mode := range []string{"word", "slot"} {
			b.Run(tc.name+"/"+mode, func(b *testing.B) {
				fn := f
				if mode == "slot" {
					fn = frames.Mixed(b, f)
				}
				n, k := engine.Int(1000), engine.Int(tc.offset)
				b.ReportAllocs()
				for b.Loop() {
					count = 0
					if v, err := fn.Call(n, k); err != nil || v.Int() != want || count != tc.offset {
						b.Fatalf("got (%v,%v), calls=%v", v, err, count)
					}
				}
			})
		}
	}
}

func TestCallbackFramePlan(t *testing.T) {
	// Neither a plain callback parameter nor a factory creates a callback host.
	const src = guardedReport + `
	func accept(func(int)int, func()func()) {}
	func mathOnly(x int) int { if x < 0 { panic("negative") }; return x*x }
	`
	for _, tc := range []struct {
		bindings                     engine.Bindings
		extra, frame, reason, caller string
	}{
		{engine.Bindings{}, "", "word", "", ""},
		{engine.Bindings{"bus": func(func()) {}}, "", "word", "", ""},
		{engine.Bindings{"bus": func(func()) {}}, "func use(){ bus(func(){}) }", "slot", "host call may reenter script", "calls square"},
		{engine.Bindings{"bus": func(func()) {}}, "var use = bus", "slot", "host call may reenter script", "calls square"},
	} {
		tc.bindings["report"] = func(string) {}
		p, q := hostPrograms(t, "callback.go", src+tc.extra, tc.bindings)
		for _, prog := range []*engine.Program{p, q} {
			plans := prog.ExplainPlan()
			if d := namedPlan(t, plans, "mathOnly"); d.Frame != "word" || d.EntryGuard != "panic" {
				t.Fatal(d)
			}
			for name, reason := range map[string]string{"square": tc.reason, "loop": tc.caller} {
				if d := namedPlan(t, plans, name); d.Frame != tc.frame || d.SlotReason != reason {
					t.Fatalf("want %s (%s): %+v", tc.frame, reason, d)
				}
			}
		}
	}
}

func TestScalarEntryReport(t *testing.T) {
	const src = guardedReport + `
	func again(x int) int { top: if x < 0 { report("again") }; if x>0 { x--; goto top }; return x }
	func late(x int) int { x++; if x<0 { report("late") }; return x }
	func dynamic(x int) int { if x<0 { number(x) }; return x }
	`
	var trace leafTrace
	var fail bool
	report := func(msg string) {
		trace.events = append(trace.events, msg)
		if fail {
			panic(msg)
		}
	}
	h := engine.Bindings{
		"report": engine.HostFunc[func(string)](func(c engine.CallFrame) { report(c.String(0)) }),
		"number": engine.HostFunc[func(int)](func(engine.CallFrame) {}),
	}
	p, err := Compile("guard.go", src, h)
	if err != nil {
		t.Fatal(err)
	}
	h["report"] = func(s string) { report("new " + s) }
	q := relinkHostProgram(t, p, h)
	for p, expected := range map[*engine.Program]string{p: "negative", q: "new negative"} {
		plans, names := p.ExplainPlan(), engine.CodeOf(p).Names
		for _, tc := range []struct{ name, frame, guard string }{
			{"square", "word", "literal_host"}, {"loop", "word", ""},
			{"again", "slot", ""}, {"late", "slot", ""}, {"dynamic", "slot", ""},
		} {
			if d := plans[names[tc.name]]; d.Frame != tc.frame || d.EntryGuard != tc.guard {
				t.Fatalf("%s: %+v", tc.name, d)
			}
		}
		f := bindProgram(t, p)("loop")
		ref := frames.Mixed(t, f)
		engine.State(f).Instance.SetDebug(func(d engine.DebugInfo) { trace.pcs = append(trace.pcs, d.PC) })
		for _, fail = range []bool{false, true} {
			for _, budget := range []int{1, 2, 3, engine.DefaultBudget} {
				got := trace.run(f, budget, engine.Int(2), engine.Int(1))
				want := trace.run(ref, budget, engine.Int(2), engine.Int(1))
				if !reflect.DeepEqual(got, want) || !slices.Contains(got.events, expected) {
					t.Fatalf("budget=%d panic=%v got=%+v want=%+v", budget, fail, got, want)
				}
			}
		}
	}
}

func TestScalarCallFallback(t *testing.T) {
	const src = `
 func Root(n int)int{return A(n)}
 func A(n int)int{if n==0{return C(n)};return B(n-1)}
 func B(n int)int{return A(n)}
 func C(n int)int{if n>0{return 1};return len(label())}
 func label()string{return "mixed"}
 func Wrapper(n int)int{return split(n)}
 ` + splitScript
	for _, memo := range []bool{false, true} {
		if memo && !engine.MemoEnabled {
			continue
		}
		bind := memoScript(t, memo, src)
		for name, want := range map[string]int{"Root": 5, "A": 5, "B": 5, "C": 1, "Wrapper": 8} {
			f := bind(name)
			if (engine.State(f).Words != nil) != (name == "Wrapper" && !memo) {
				t.Fatalf("memo=%t %s compact=%t", memo, name, engine.State(f).Words != nil)
			}
			v, e := f.Call(engine.Int(6))
			if e != nil || v.Int() != want {
				t.Fatal(name, v, e)
			}
		}
	}
}

func TestRecursiveWords(t *testing.T) {
	const src = `package main
  func walk(n int,x float64,flag bool)(int,float64,bool){
   var label string
   _ = label
   if n==0{return 0,x,flag}
   a,b,c:=walk(n-1,x+0.25,!flag)
   return a+n,b,c
  }`
	for _, prog := range programVariants(t, src) {
		fast := bindProgram(t, prog)("walk")
		plain := frames.Mixed(t, fast)
		type trace struct {
			pcs           []uintptr
			vars          []any
			enters, exits int
			depth         []int
		}
		run := func(f *engine.Func) trace {
			var log trace
			engine.State(f).Instance.SetFuncHook(func(engine.DebugInfo) { log.enters++ }, func(engine.DebugInfo) { log.exits++ })
			engine.State(f).Instance.SetDebug(func(d engine.DebugInfo) {
				log.pcs = append(log.pcs, d.PC)
				if _, v, ok := AsVar(&d); ok {
					log.vars = append(log.vars, v)
				}
			})
			f.Budget = 1
			v, err := f.Call(engine.Int(7), engine.Float(1), engine.Bool(true))
			for err == engine.ErrBudget && len(log.depth) < 1000 {
				log.depth = append(log.depth, len(f.Stack()))
				v, err = f.Resume()
			}
			if err != nil || !reflect.DeepEqual(v.Interface(), []any{28, 2.75, false}) || log.enters != 8 || log.exits != 8 || len(log.vars) == 0 {
				t.Fatal(v, err, log)
			}
			return log
		}
		got, want := run(fast), run(plain)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("compact %+v, mixed %+v", got, want)
		}
	}
}

func TestRecursiveWordsReset(t *testing.T) {
	f := memoScript(t, false, `func f(n int)(int,int){
    if n<=0{return n,24/n}
    x,y:=f(n-1)
    return x+n,y
 }`)("f")
	if engine.State(f).Words == nil {
		t.Fatal("not compact")
	}
	f.Budget = 50
	if _, err := f.Call(engine.Int(20)); err != engine.ErrBudget || len(f.Stack()) < 2 {
		t.Fatal("no suspended calls", err)
	}
	if err := f.Cancel(); err != nil {
		t.Fatal(err)
	}
	f.Budget = engine.DefaultBudget
	for _, trial := range []struct {
		n     int
		fault string
	}{{7, "divide by zero"}, {engine.DefaultMaxCallFrames, "stack limit"}} {
		if _, err := f.Call(engine.Int(trial.n)); err == nil || !strings.Contains(err.Error(), trial.fault) {
			t.Fatal(trial, err)
		}
		if v, err := f.Call(engine.Int(-2)); err != nil || !reflect.DeepEqual(v.Interface(), []any{-2, -12}) {
			t.Fatal(v, err)
		}
	}
}
