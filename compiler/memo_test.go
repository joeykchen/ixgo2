//go:build !ixgo2_nomemo

package compiler

import (
	"errors"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/ixgotest/frames"
	"github.com/joeykchen/ixgo2/internal/memo"
)

func TestMemoBudget(t *testing.T) {
	var plain int
	for _, on := range []bool{false, true} {
		f := memoScript(t, on, splitScript)("split")
		f.Budget = 1
		steps := 1
		v, e := f.Call(engine.Int(12))
		for e == engine.ErrBudget && steps < 20000 {
			v, e = f.Resume()
			steps++
		}
		if e != nil || v.Int() != 144 || engine.State(f).Cache.Len() != 0 || engine.State(f).Entry.Memo != on {
			t.Fatalf("enabled=%v steps=%d result=%v, err=%v", on, steps, v, e)
		}
		if !on {
			plain = steps
			continue
		}
		if steps >= plain {
			t.Fatalf("no savings: %d vs %d", steps, plain)
		}
		_, e = f.Call(engine.Int(12))
		for n := 0; e == engine.ErrBudget && engine.State(f).Cache.Len() == 0 && n < 1000; n++ {
			_, e = f.Resume()
		}
		if e != engine.ErrBudget || engine.State(f).Cache.Len() == 0 {
			t.Fatal("no suspended cache")
		}
		if e = f.Cancel(); e != nil || engine.State(f).Cache.Len() != 0 {
			t.Fatal("retained canceled cache")
		}
		events := 0
		engine.State(f).Instance.SetDebug(func(engine.DebugInfo) {
			events++
			if engine.State(f).Cache.Len() != 0 {
				t.Fatal("cached observed call")
			}
		})
		v, e = f.Call(engine.Int(12))
		for n := 1; e == engine.ErrBudget && n < 20000; n++ {
			if events != n {
				t.Fatalf("budget=1: %d events after %d steps", events, n)
			}
			v, e = f.Resume()
		}
		if e != nil || v.Int() != 144 || events != plain {
			t.Fatal(e, v, events, plain)
		}
	}
}

func TestMemoArguments(t *testing.T) {
	const src = `
 func modify(n,seed int) int {
  n--
  if n<0{return seed}
  seed*=2
  return modify(n,seed)+modify(n,seed+1)
 }
 func sign(x float64) float64 {
  if x==0{return x}
  z:=x-x
  return 1/sign(z)+1/sign(-z)
 }
 var calls int
 func effects(n int)int{calls++;if n<2{return n};return effects(n-1)+effects(n-2)}
 func divide(n int)int{if n<1{return 1/n};if n==1{return 1};return divide(n-1)+divide(n-2)}
 func relay(n int,f func()int)int{if n==0{return f()};return relay(n-1,f)+relay(n-1,f)}
 func pass(n int,f func()int)int{if n==0{return 1};return pass(n-1,f)+pass(n-1,f)}
 func apply()int{return relay(3,func()int{calls++;return 1})+pass(3,nil)}
 `
	fast := memoScript(t, true, src)
	for name, want := range map[string]bool{"modify": true, "sign": true, "effects": false, "divide": true, "relay": false, "pass": true} {
		if engine.State(fast(name)).Entry.Memo != want {
			t.Fatal("eligibility", name)
		}
	}
	plain, cached := memoScript(t, false, src)("modify"), fast("modify")
	for n := 0; n <= 8; n++ {
		want, e1 := plain.Call(engine.Int(n), engine.Int(3))
		got, e2 := cached.Call(engine.Int(n), engine.Int(3))
		if e1 != nil || e2 != nil || want.Int() != got.Int() {
			t.Fatal(n, want, got, e1, e2)
		}
	}
	if v, e := fast("sign").Call(engine.Float(1)); e != nil || !math.IsNaN(v.Float()) {
		t.Fatal("signed zero", v, e)
	}
	if _, e := fast("effects").Call(engine.Int(5)); e != nil {
		t.Fatal(e)
	}
	if v, e := fast("apply").Call(); e != nil || v.Int() != 16 {
		t.Fatal(v, e)
	}
	f := fast("divide")
	if calls, ok := engine.State(f).Instance.Global("calls"); !ok || calls.Int() != 23 {
		t.Fatal(calls)
	}
	for range 2 {
		_, e := f.Call(engine.Int(3))
		var p *engine.PanicError
		if !errors.As(e, &p) || engine.State(f).Cache.Len() != 0 {
			t.Fatal("lost arithmetic fault", e)
		}
	}
}

var memoFloatBits = [][2]uint64{
	{0, 1 << 63},                             // +0 and -0
	{0x7ff8000000000001, 0x7ff8000000000002}, // distinct payloads
	{0x7ff8000000000001, 0x7ff0000000000001}, // quiet and signaling
	{0x7ff8000000000001, 0x7ff8000000000001},
}

// Return the second sibling's bits unchanged. Merging distinct keys
// returns the first value, while missing repeated NaNs exhausts the budget.
func TestMemoFloatKeys(t *testing.T) {
	const src = `
 func arg(n int,x,y float64)float64{
  if n==0{return x}
  arg(n-1,x,x)
  return arg(n-1,y,y)
 }
 func state(n int,x,y float64,p *float64)float64{
  if n==0{return *p}
  *p=x;state(n-1,x,y,p)
  *p=y;return state(n-1,x,y,p)
 }
 func snapshot(n int,x,y float64)float64{var v float64;return state(n,x,y,&v)}
 `
	for _, p := range statePrograms(t, src) {
		bind := bindProgram(t, p)
		for _, name := range []string{"arg", "snapshot"} {
			f := bind(name)
			f.Budget = 2000
			for _, pair := range memoFloatBits {
				x, y := math.Float64frombits(pair[0]), math.Float64frombits(pair[1])
				v, err := f.Call(engine.Int(20), engine.Float(x), engine.Float(y))
				if err != nil {
					t.Fatal(name, err)
				}
				if got := math.Float64bits(v.Float()); got != pair[1] {
					t.Fatalf("%s: got %#x, want %#x", name, got, pair[1])
				}
			}
		}
	}
}

func TestMemoLimits(t *testing.T) {
	f := memoScript(t, true, `
 func nested(n int)int{
  if n<0{return nested(0)+nested(-n)}
  if n==0{return 1}
  return nested(n-1)+1
 }`)("nested")
	f.Budget = 256
	v, e := f.Call(engine.Int(memo.Limit + 100))
	peak := 0
	for n := 0; e == engine.ErrBudget && n < 1000; n++ {
		peak = max(peak, engine.State(f).Cache.Len())
		v, e = f.Resume()
	}
	if e != nil || v.Int() != memo.Limit+101 || peak != memo.Limit || engine.State(f).Cache.Len() != 0 {
		t.Fatal(v, e, peak)
	}
	// A cached base case at depth one must not suppress a stack limit fault
	// when the same arguments are reached with no free frame left.
	f.Budget = engine.DefaultBudget
	_, e = f.Call(engine.Int(1 - engine.DefaultMaxCallFrames))
	if e == nil || !strings.Contains(e.Error(), "stack limit") || engine.State(f).Cache.Len() != 0 {
		t.Fatal("stack exhaustion", e)
	}
}

func TestMemoHooks(t *testing.T) {
	f := memoScript(t, true, splitScript)("split")
	entered, left := 0, 0
	engine.State(f).Instance.SetFuncHook(func(engine.DebugInfo) { entered++ }, func(engine.DebugInfo) { left++ })
	if v, e := f.Call(engine.Int(5)); e != nil || v.Int() != 5 || entered != 15 || left != 15 {
		t.Fatalf("events %d/%d result %v error %v", entered, left, v, e)
	}
	engine.State(f).Instance.SetFuncHook(nil, nil)
	engine.State(f).Instance.SetPanic(func(*engine.PanicInfo) {})
	f.Budget = 1
	v, e := f.Call(engine.Int(5))
	for n := 0; e == engine.ErrBudget && n < 1000; n++ {
		if engine.State(f).Cache.Len() != 0 {
			t.Fatal("cached observed call")
		}
		v, e = f.Resume()
	}
	if e != nil || v.Int() != 5 {
		t.Fatal(v, e)
	}
}

func TestMemoDispatch(t *testing.T) {
	const src = `package main
 func tree(n int, p *int){ if n==0{*p+=1;return};tree(n-1,p);tree(n-1,p) }
 func Run(n int) int { total:=1; tree(n,&total); return total }`
	for _, enabled := range []bool{false, true} {
		p, e := (Options{Memoize: enabled}).CompileFiles(map[string]string{"tree.go": src}, nil)
		if e != nil {
			t.Fatal(e)
		}
		q, e := reloadProgram(t, p)
		if e != nil {
			t.Fatal(e)
		}
		for _, prog := range []*engine.Program{p, q} {
			bind := bindProgram(t, prog)
			fn := engine.State(bind("tree")).Entry
			seen := map[engine.Opcode]bool{}
			for pc, in := range fn.ExecutionCode() {
				switch fn.Code[pc].Op {
				case engine.OpMemoCall, engine.OpMemoReturn, engine.OpMemoWriteRef:
					t.Fatalf("memo opcode leaked into image at pc %d", pc)
				}
				seen[in.Op] = true
			}
			for base, special := range map[engine.Opcode]engine.Opcode{engine.OpCall: engine.OpMemoCall, engine.OpReturn: engine.OpMemoReturn, engine.OpWriteRef: engine.OpMemoWriteRef} {
				if seen[base] == enabled || seen[special] != enabled {
					t.Fatalf("memo=%v opcodes=%v", enabled, seen)
				}
				if fn.ValidImageInstruction(0, engine.Instruction{Op: special}) {
					t.Fatal("accepted runtime opcode", special)
				}
			}
			run := bind("Run")
			v, _, err := frames.Invoke(run, 1, engine.Int(3))
			state := engine.State(run)
			if err != nil || v.Int() != 9 || len(state.Frames) != 0 || state.Cache.Len() != 0 {
				t.Fatalf("memo=%v result=%v err=%v frames=%d cached=%d", enabled, v, err, len(state.Frames), state.Cache.Len())
			}
		}
	}
}

const memoBenchSource = `package main
 func fib(n int)int{if n<2{return n};return fib(n-1)+fib(n-2)}
 func Run(n int)int{return fib(n)}
 func triple(n int)int{if n<3{return n};return triple(n-1)+triple(n-2)+triple(n-3)}
 type T struct{}
 func(t T)Help(n int)int{return n+2}
 func(t T)Rec(n int)int{if n<2{return t.Help(n)-2};return t.Rec(n-1)+t.Rec(n-2)}
 func Empty(n int)int{var t T;return t.Rec(n)}
 type S struct{Factor int}
 func(s S)Rec(n int)int{if n<2{return s.Factor*n};return s.Rec(n-1)+s.Rec(n-2)}
 func Fields(n int)int{return S{3}.Rec(n)}
 func(s S)Sum(n int)int{if n==0{return s.Factor};return s.Sum(n-1)+1}
 func Linear(n int)int{return S{5}.Sum(n)}
`

func BenchmarkMemoRecursion(b *testing.B) {
	p, err := (Options{Memoize: true}).CompileFiles(map[string]string{"memo.go": memoBenchSource}, nil)
	if err != nil {
		b.Fatal(err)
	}
	i, err := p.New()
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		n, want int
	}{
		{"Run", 20, 6765}, {"triple", 20, 101902},
		{"Empty", 20, 6765}, {"Fields", 20, 3 * 6765},
		{"Linear", 200, 205},
	} {
		b.Run(tc.name, func(b *testing.B) {
			f, e := i.Bind(tc.name)
			if e != nil {
				b.Fatal(e)
			}
			n := engine.Int(tc.n)
			if v, e := f.Call(n); e != nil || v.Int() != tc.want {
				b.Fatal(v, e)
			}
			b.ReportAllocs()
			for b.Loop() {
				if v, e := f.Call(n); e != nil || v.Int() != tc.want {
					b.Fatal(v, e)
				}
			}
		})
	}
}

// Equal function IDs and arguments in different programs must never
// share results, even when one call yields to another between returns.
func TestMemoTableIsolation(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      int
	}{
		{"fib", splitScript, 144},
		{"double", `func split(n int)int{if n<2{return 2*n};return split(n-1)+split(n-2)}`, 288},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := memoScript(t, true, tc.src)("split")
			other := memoScript(t, true, `func split(n int)int{if n<2{return 3*n};return split(n-1)+split(n-2)}`)("split")
			f.Budget = 1
			for range 10 {
				v, e := f.Call(engine.Int(12))
				for e == engine.ErrBudget && engine.State(f).Cache.Len() < 3 {
					v, e = f.Resume()
				}
				if e != engine.ErrBudget {
					t.Fatal("no active table", e)
				}
				if got, err := other.Call(engine.Int(12)); err != nil || got.Int() != 432 || engine.State(other).Cache.Len() != 0 {
					t.Fatal(got, err)
				}
				for e == engine.ErrBudget {
					v, e = f.Resume()
				}
				if e != nil || v.Int() != tc.want || engine.State(f).Cache.Len() != 0 {
					t.Fatal(v, e)
				}
			}
		})
	}
}

func TestMemoReverseOrder(t *testing.T) {
	// The first branch visits a smaller argument on a shallower stack.
	// Requiring later hits to be as shallow makes this recurrence quadratic.
	f := memoScript(t, true, `func pair(n int)(int,int){
        if n<3{return 0,n}
        a,b:=pair(n-2)
        c,d:=pair(n-1)
        return a+d,b+c
    }`)("pair")
	const n = 80
	a, b, c, d := 0, 1, 0, 2
	for i := 3; i <= n; i++ {
		a, b, c, d = c, d, a+d, b+c
	}
	f.Budget = 5000
	v, err := f.Call(engine.Int(n))
	if err != nil {
		t.Fatal(err)
	}
	if r := v.Results(); len(r) != 2 || r[0].Int() != c || r[1].Int() != d {
		t.Fatal(v, c, d)
	}
}

func TestMemoNestedHitLimit(t *testing.T) {
	// Cache search(2), then cache search(-2) via a hit. The last call
	// has room for search(-2) itself but not for the subtree it reused.
	f := memoScript(t, true, `func search(n int)int{
        switch n {
        case -1: return search(2)+search(-2)+search(-3)
        case -2: return search(2)
        case -`+strconv.Itoa(engine.DefaultMaxCallFrames-1)+`:return search(-2)
        case 0:return 1
        }
        return search(n-1)
    }`)("search")
	if !engine.State(f).Entry.Memo {
		t.Fatal("inactive cache")
	}
	if v, e := f.Call(engine.Int(-1)); e == nil || !strings.Contains(e.Error(), "stack limit") {
		t.Fatal(v, e)
	}
}

func TestMemoWideChild(t *testing.T) {
	// Exercise mixed register sizes at the slot limit without allocating
	// a million live registers.
	f := memoScript(t, true, splitScript)("split")
	fn := engine.State(f).Entry
	args, results := []engine.Slot{{I: 3}}, make([]engine.Slot, 1)
	child := engine.Frame{Fn: &engine.Function{FunctionCode: engine.FunctionCode{Size: 2*engine.MemoBlock + 1}}}
	key := fn.MemoKey(args)
	engine.State(f).Cache.Save(&key, memo.Entry{Cost: child.MemoCost()})
	engine.State(f).Frames = append(engine.State(f).Frames, engine.Frame{Fn: fn, Base: engine.MaxSlots - fn.Size - 2*engine.MemoBlock})
	if engine.MemoCall(f, fn, args, results) {
		t.Fatal("wide child exceeded slot ceiling")
	}
	engine.State(f).Frames[0].Base -= engine.MemoBlock
	if !engine.MemoCall(f, fn, args, results) || engine.State(f).Frames[0].MemoPeak != 3 {
		t.Fatal("wide child not reused")
	}
}

func TestMemoBitwiseFields(t *testing.T) {
	const src = `
 type Pair struct{x int8;y uint16}
 type State struct{p Pair; mask uint64; sum int; tag string}
 func(s *State) update(k int){
    s.p.x &= int8(k)
    s.p.x ^= 5
    s.p.y |= uint16(k)
    s.p.y &^= 2
    s.mask = ^s.mask
    s.sum = -s.sum
    s.sum += k
 }
 func(s *State) tree(n,k int) int {
    s.update(k)
    if n==0{return 1}
    a:=s.tree(n-1,k)
    s.p.x = int8(n)^s.p.x
    s.p.y = uint16(n)|s.p.y
    s.mask ^= uint64(n)
    return a+s.tree(n-1,k)
 }
 func Run(n,x,k int)(int,int8,uint16,uint64,int,string){
    s:=&State{Pair{int8(x),uint16(x+1)},uint64(x),x,"untouched"}
    return s.tree(n,k),s.p.x,s.p.y,s.mask,s.sum,s.tag
 }`
	plain := memoScript(t, false, src)("Run")
	for _, p := range statePrograms(t, src) {
		fast := bindProgram(t, p)("Run")
		for _, k := range []int{-255, 0, 3, 127, 1<<33 + 7} {
			args := []engine.Value{engine.Int(9), engine.Int(-128 + k), engine.Int(k)}
			want, e := plain.Call(args...)
			if e != nil {
				t.Fatal(e)
			}
			fast.Budget = 1
			got, e := fast.Call(args...)
			for n := 1; e == engine.ErrBudget && n < 1500; n++ {
				got, e = fast.Resume()
			}
			if e != nil || !reflect.DeepEqual(got.Interface(), want.Interface()) {
				t.Fatal(k, got.Interface(), want.Interface(), e)
			}
		}
	}
}

// The same field can use two incompatible operations, or escape into a
// dependent read. Preserve the exact bits in both cases.
func TestMemoBitwiseDependent(t *testing.T) {
	const src = `
 type Box struct{a,b,c,d uint8}
 func(s *Box) tree(n int) {
    if n>0{s.tree(n-1)}
    s.a ^= uint8(n); s.a += 3
    s.b = s.b ^ s.b
    s.c = uint8(n) &^ s.c
    s.d = ^s.d
    if n>0{s.tree(n-1)}
 }
 func Run(n int)(uint8,uint8,uint8,uint8){
    s:=&Box{99,65,7,140}
    s.tree(n)
    return s.a,s.b,s.c,s.d
 }`
	plain := memoScript(t, false, src)("Run")
	for _, p := range statePrograms(t, src) {
		for _, fn := range engine.CodeOf(p).Funcs {
			if fn.Name == "tree" {
				u := fn.Update
				if !u.Exact() || u.Keys != 3 || len(u.Effects()) != 1 || u.Effects()[0].Path[0] != 4 {
					t.Fatal("missing dependency", u)
				}
			}
		}
		f := bindProgram(t, p)("Run")
		for n := range 9 {
			a, e := plain.Call(engine.Int(n))
			b, err := f.Call(engine.Int(n))
			if e != nil || err != nil || !reflect.DeepEqual(a.Interface(), b.Interface()) {
				t.Fatal(n, a, b, e, err)
			}
		}
	}
}

func TestMemoReceiverGraph(t *testing.T) {
	const source = `
 type T struct{}
 func(t T) Step(n int)int{return n+1}
 func(t T) Chain(n int)int{return t.Step(n)}
 func(t T) Wrap(n int)int{return t.Sum(n)}
 func(t T) Start(n int)int{return n+3}
 func(t T) Sum(n int)int{if n<2{return t.Start(n)-3};return t.Sum(n-1)+t.Sum(n-2)}
 func(t T) A(n int)int{if n==0{return 1};return t.B(n-1)}
 func(t T) B(n int)int{return t.A(n)}
 var counter int
 func(t T) Touch(n int)int{counter++;return n}
 func(t T) Effect(n int)int{if n==0{return t.Touch(n)};return t.Effect(n-1)+t.Effect(n-1)}
 func(t T) Use(n int)int{if n==0{return 2};return t.Effect(n-1)+t.Use(n-1)}
 func Calc(n int)int{var t T;return t.Wrap(n)+t.Chain(n)+t.B(n)}
 func Run(n int)int{var t T;return t.Use(n)+counter}
 `
	f := memoScript(t, true, source)
	want := map[string]bool{"Sum": true, "Start": true}
	for _, fn := range engine.CodeOf(engine.State(f("Run")).Entry.Module).Funcs {
		if fn.Memo != want[fn.Name] {
			t.Errorf("memo %s=%v", fn.Name, fn.Memo)
		}
	}
	if v, e := f("Run").Call(engine.Int(4)); e != nil || v.Int() != 17 {
		t.Fatal(v, e)
	}
	cal := f("Calc")
	cal.Budget = 1200
	if v, e := cal.Call(engine.Int(25)); e != nil || v.Int() != 75052 {
		t.Fatal(v, e)
	}
	if _, e := cal.Call(engine.Int(25)); e != nil {
		t.Fatal(e)
	}
}

func TestMemoBranching(t *testing.T) {
	const src = `package main
 type T struct{}
 func(t T) Step(n int)int{return n+1}
 func(t T) Linear(n int)int{if n==0{return 0};return t.Step(t.Linear(n-1))}
 func(t T) A(n int)int{if n<2{return n};return t.B(n-1)+t.B(n-2)}
 func(t T) B(n int)int{return t.A(n)}
 func inc(p *int,n int){if n==0{return};*p+=1;inc(p,n-1)}
 func unused() {}
 func run()int{var t T;var n int;inc(&n,3);return t.Linear(2)+t.A(7)+n}
 `
	programs := compileAndReload(t, Options{Memoize: true}, src)
	p := programs[0]
	trimmed := reloadEntry(t, p, "run")
	for _, q := range append(programs, trimmed) {
		for _, fn := range engine.CodeOf(q).Funcs {
			if fn.Memo != (fn.Name == "A" || fn.Name == "B") {
				t.Fatalf("memo %s=%v", fn.Name, fn.Memo)
			}
		}
		checkReferenceResult(t, q, 18)
	}
	compiledFunc(p, "inc").Memo = true
	if _, err := reloadProgram(t, p); err == nil {
		t.Fatal("accepted a linear update")
	}
	for _, fn := range engine.CodeOf(trimmed).Funcs {
		if fn.Name == "Linear" || fn.Name == "Step" {
			engine.CodeOf(trimmed).SetMemoFields(fn.ID, []engine.Kind{})
			fn.Memo = true
		}
	}
	if _, err := reloadProgram(t, trimmed); err == nil {
		t.Fatal("accepted a linear method with a helper")
	}
}

func TestMemoReceiverIdentity(t *testing.T) {
	const src = `
 type S struct{Factor int}
 func(s S) A(n int)int{if n<=0{return s.Factor};return s.B(n-1)+s.C(n-1)}
 func(s S) B(n int)int{if n<=0{return s.Factor+1};return s.A(n-1)+s.A(n-1)}
 func(s S) C(n int)int{if n<=0{return s.Factor-1};return s.A(n-1)+s.B(n-1)}
 func Run(n int)int{return S{2}.A(n)+S{3}.B(n)}
 `
	slow, fast := memoScript(t, false, src)("Run"), memoScript(t, true, src)("Run")
	for n := 0; n <= 9; n++ {
		a, e := slow.Call(engine.Int(n))
		if e != nil {
			t.Fatal(e)
		}
		fast.Budget = 1
		b, e := fast.Call(engine.Int(n))
		for e == engine.ErrBudget {
			b, e = fast.Resume()
		}
		if e != nil || a.Int() != b.Int() || engine.State(fast).Cache.Len() != 0 {
			t.Fatalf("%d: %v %v %v", n, a, b, e)
		}
	}
}

func TestMemoReceiverBoundaries(t *testing.T) {
	if engine.MaxMemoArgs != memo.MaxArgs {
		t.Fatal("image and runtime memo key widths differ")
	}
	const src = `
 type T struct{ x int; rate float64; on bool }
 func(t T) Fit(n int)int{if n==0{return t.x};return t.Fit(n-1)+t.Fit(n-1)}
 func(t T) TooMany(n,x int)int{if n==0{return t.x};return t.TooMany(n-1,x)+t.TooMany(n-1,x)}
 func(t *T) Mutable(n int)int{t.x++;if n==0{return t.x};return t.Mutable(n-1)+t.Mutable(n-1)}
 type Q struct{ptr *int}
 func(q Q) Alias(n int)int{if n==0{return *q.ptr};return q.Alias(n-1)+q.Alias(n-1)}
 func Run()int{t:=T{x:1};return t.Mutable(2)}
 `
	f := memoScript(t, true, src)("Run")
	var fit *engine.Function
	for _, fn := range engine.CodeOf(engine.State(f).Entry.Module).Funcs {
		if fn.Name == "Fit" {
			fit = fn
		}
		if fn.Memo != (fn.Name == "Fit") {
			t.Errorf("memo %s=%v", fn.Name, fn.Memo)
		}
	}
	if fit == nil {
		t.Fatal("missing method")
	}
	args := []engine.Slot{{X: engine.Fields{{I: 1}, {F: 1.5}, {B: true}}}, {I: 5}}
	k := fit.MemoKey(args)
	r := args[0].X.(engine.Fields)
	for j := range r {
		old := r[j]
		r[j] = engine.Slot{}
		if k == fit.MemoKey(args) {
			t.Fatal("ignored field", j)
		}
		r[j] = old
	}
	for _, pair := range memoFloatBits {
		r[1].F = math.Float64frombits(pair[0])
		first := fit.MemoKey(args)
		r[1].F = math.Float64frombits(pair[1])
		if (first == fit.MemoKey(args)) != (pair[0] == pair[1]) {
			t.Fatalf("receiver keys disagree for %#x and %#x", pair[0], pair[1])
		}
	}
	if v, e := f.Call(); e != nil || v.Int() != 24 {
		t.Fatal(v, e)
	}
}

func TestMemoGenericReceiver(t *testing.T) {
	const src = `
 type Box[T ~int] struct{ V T }
 func (b Box[T]) Sum(n int) T { if n<=0 {return b.V}; return b.Sum(n-1)+b.Sum(n-1) }
 func (b *Box[T]) Touch(n int) T { b.V++; if n<=0{return b.V}; return b.Touch(n-1)+b.Touch(n-1) }
 func Sum(n int) int { return Box[int]{3}.Sum(n) }
 func Touch(n int) int { b:=Box[int]{1};return b.Touch(n) }
 `
	for _, enabled := range []bool{false, true} {
		f := memoScript(t, enabled, src)
		sum := f("Sum")
		sum.Budget = 2000
		v, e := sum.Call(engine.Int(20))
		if enabled {
			if e != nil || v.Int() != 3<<20 {
				t.Fatal(v, e)
			}
		} else if e != engine.ErrBudget {
			t.Fatal(e)
		}
		if v, e := f("Touch").Call(engine.Int(2)); e != nil || v.Int() != 24 {
			t.Fatal(v, e)
		}
	}
}

const memoImageSource = `package main
 type S struct{X int; F float32; B bool}
 func(s S) Rec(n int)int{
  if n<2 {if s.B{return n+s.X+int(s.F)};return n}
  return s.Rec(n-1)+s.Rec(n-2)
 }
 type Empty struct{}
 func(e Empty) Fib(n int) int{if n<2{return n};return e.Fib(n-1)+e.Fib(n-2)}
 func Run(n int)int{a:=S{2,3,true};b:=Empty{};return a.Rec(n)+b.Fib(n)}
 var count int
 func(s S) Touch(n int)int{count++;if n<2{return 1};return s.Touch(n-1)+s.Touch(n-2)}
 func Effects()int{var s S;s.Touch(4);return count}
 `

func compileMemoImage(t *testing.T, enabled bool) *engine.Program {
	t.Helper()
	p, err := (Options{Memoize: enabled}).CompileFiles(map[string]string{"memo.go": memoImageSource}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMemoReceiverImage(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		p := compileMemoImage(t, enabled)
		for range 2 {
			restored, err := reloadProgram(t, p)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(engine.CodeOf(p).MemoFields, engine.CodeOf(restored).MemoFields) {
				t.Fatal("fields", engine.CodeOf(p).MemoFields, engine.CodeOf(restored).MemoFields)
			}
			p = restored
			for _, fn := range engine.CodeOf(p).Funcs {
				_, hasFields := engine.CodeOf(p).MemoFields[fn.ID]
				if hasFields != fn.Memo || fn.Memo != (enabled && (fn.Name == "Rec" || fn.Name == "Fib")) {
					t.Fatal("memo", fn.Name, fn.Memo, "fields", hasFields)
				}
			}
			i, err := p.New()
			if err != nil {
				t.Fatal(err)
			}
			f, err := i.Bind("Run")
			if err != nil {
				t.Fatal(err)
			}
			f.Budget = 2000
			result, err := f.Call(engine.Int(24))
			if !enabled {
				if err != engine.ErrBudget {
					t.Fatal("unexpected cache", err)
				}
				if err = f.Cancel(); err != nil {
					t.Fatal(err)
				}
			} else if err != nil || result.Int() != 2*46368+5*75025 {
				t.Fatal(result, err)
			}
			effects, err := i.Bind("Effects")
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []int{9, 18} {
				if got, e := effects.Call(); e != nil || got.Int() != want {
					t.Fatal(got, e)
				}
			}
		}
	}
}

func TestMemoImageRejectsInvalidPlan(t *testing.T) {
	p := compileMemoImage(t, true)
	check := func() {
		t.Helper()
		if got, err := reloadProgram(t, p); err == nil || got != nil {
			t.Fatal("invalid memo accepted")
		}
	}
	for _, f := range engine.CodeOf(p).Funcs {
		if f.Name == "Touch" {
			f.Memo = true
			check()
			f.Memo = false
		}
		if f.Name == "Rec" {
			old := engine.CodeOf(p).MemoFields[f.ID]
			delete(engine.CodeOf(p).MemoFields, f.ID)
			check()
			for _, fields := range [][]engine.Kind{{engine.PointerKind}, {engine.Void}, {engine.Integer, engine.Integer, engine.Integer, engine.Integer, engine.Integer}} {
				engine.CodeOf(p).MemoFields[f.ID] = fields
				check()
			}
			engine.CodeOf(p).MemoFields[f.ID] = old
		}
	}
	engine.CodeOf(p).MemoFields[engine.CodeOf(p).Names["Run"]] = []engine.Kind{engine.Integer}
	check()
}

func TestReplMemoBudget(t *testing.T) {
	r := NewRepl(nil)
	r.Options.Memoize = true
	if _, _, err := r.Eval(splitScript); err != nil {
		t.Fatal(err)
	}
	f, err := r.Instance().Bind("split")
	if err != nil {
		t.Fatal(err)
	}
	f.Budget = 1000
	if v, err := f.Call(engine.Int(18)); err != nil || v.Int() != 2584 {
		t.Fatalf("split(18) = %v, %v", v, err)
	}
}
