package compiler

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
)

func compiledFunc(p *engine.Program, name string) *engine.Function {
	code := engine.CodeOf(p)
	id, found := code.Names[name]
	if !found {
		panic("missing compiled function " + name)
	}
	return code.Funcs[id]
}

func currentFrame(f *engine.Func) engine.Frame {
	frames := engine.State(f).Frames
	return frames[len(frames)-1]
}

func memoScript(t *testing.T, on bool, src string) func(string) *engine.Func {
	t.Helper()
	p, err := (Options{Memoize: on}).CompileFiles(map[string]string{"memo.go": "package main\n" + src}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return bindProgram(t, p)
}

// All functions returned by this binder share one fresh instance.
func bindProgram(t testing.TB, p *engine.Program) func(string) *engine.Func {
	t.Helper()
	i, err := p.New()
	if err != nil {
		t.Fatal(err)
	}
	return func(name string) *engine.Func {
		t.Helper()
		f, err := i.Bind(name)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
}

const splitScript = `func split(n int)int{
 if n<2{return n}
 return split(n-1)+split(n-2)
}`

// Unrelated signatures use distinct IDs. Parameter names and aliases do
// not affect identity, including a repeat after intervening declarations.
func TestCompilerSignatureIDs(t *testing.T) {
	const source = `package main
 type A int
 type Alias = A
 type B int
 func First(fn func(x A)){}
 func Other(fn func(B)){}
 func Slice(fn func([]A)){}
 func Variadic(fn func(...A)){}
 func Repeat(fn func(y Alias)){}
 func Again(fn func([]Alias)){}
 `
	want := map[string]int{"First": 1, "Other": 2, "Slice": 3, "Variadic": 4, "Repeat": 1, "Again": 3}
	for _, prog := range programVariants(t, source) {
		for name, id := range want {
			fn, ok := engine.CodeOf(prog).Names[name]
			if !ok {
				t.Fatal("missing function", name)
			}
			if got := engine.CodeOf(prog).Funcs[fn].Input(0).Callback; got != id {
				t.Errorf("%s: signature %d, want %d", name, got, id)
			}
		}
	}
}

func TestUnusedStubPackageUses(t *testing.T) {
	opt := Options{AllowUnused: true}
	files := map[string]string{
		"a.go": "package main; func unused();func later() int;func external() int",
		"b.go": "package main; func Run()int{later:=5;return later}",
	}
	bindings := engine.Bindings{"external": func() int { return 9 }}
	p, err := opt.CompileFiles(files, bindings)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := engine.CodeOf(p).Names["later"]; ok {
		t.Fatal("local shadow kept an unused declaration")
	}
	if _, ok := engine.CodeOf(p).Names["external"]; !ok {
		t.Fatal("omitted an explicit binding")
	}
	files["c.go"] = "package main; var callback = later"
	if _, err := opt.CompileFiles(files, bindings); err == nil || !strings.Contains(err.Error(), "later missing function body") {
		t.Fatalf("cross-file reference: %v", err)
	}
}

func BenchmarkCompileIndexes(b *testing.B) {
	for _, size := range []int{512, 2048} {
		var callbacks, stubs strings.Builder
		callbacks.WriteString("package main\n")
		stubs.WriteString("package main\nfunc keep(n int)int{return n}\n")
		for n := range size {
			fmt.Fprintf(&callbacks, "type V%[1]d int\nfunc apply%[1]d(f func(V%[1]d)){}\n", n)
			fmt.Fprintf(&stubs, "func unused%d()int\n", n)
		}
		stubs.WriteString("func Run()int{sum:=0\n")
		for n := range size {
			fmt.Fprintf(&stubs, "sum+=keep(%d)\n", n)
		}
		stubs.WriteString("return sum}\n")
		measure := func(name, src string, opt Options) {
			b.Run(fmt.Sprintf("%s/%d", name, size), func(b *testing.B) {
				files := map[string]string{"main.go": src}
				b.ReportAllocs()
				for b.Loop() {
					if _, err := opt.CompileFiles(files, nil); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
		measure("Signatures", callbacks.String(), Options{})
		measure("Stubs", stubs.String(), Options{AllowUnused: true})
	}
}

func TestImageCallbackSlots(t *testing.T) {
	for _, ids := range [][]int{{1}, {-1, 0, 1}, {1, 2, 0}, {1, 0, -1}, {1, 0, 1, 2}} {
		v := engine.FunctionImage{Signatures: ids}
		f := engine.Function{FunctionCode: engine.FunctionCode{Params: []engine.Kind{engine.Integer, engine.Callable}}}
		if err := v.RestoreInputs(&f); err == nil {
			t.Fatalf("accepted signature table %v", ids)
		}
	}
}

func BenchmarkCompileSpecializations(b *testing.B) {
	for _, n := range []int{128, 1024} {
		var src strings.Builder
		src.WriteString("package main\nfunc tag[T any]()int{return 1}\nfunc run(){\n")
		for i := range n {
			fmt.Fprintf(&src, "tag[[%d]int]()\n", i)
		}
		src.WriteString("}\n")
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Compile("m.go", src.String(), nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestSpecializationIdentity(t *testing.T) {
	p, err := Compile("args.go", `package main
 type A int
 type B int
 type Alias = A
 type Pair[T,U any] struct{}
 func (Pair[T,U]) method() {}
 func tag[T,U any]() int { return 1 }
 func run() {
  tag[A,B]();tag[Alias,B]();tag[B,A]();tag[[]A,B]();tag[[]Alias,B]()
  Pair[A,B]{}.method();Pair[Alias,B]{}.method();Pair[B,A]{}.method()
 }
 `, nil)
	if err != nil {
		t.Fatal(err)
	}
	n := map[string]int{}
	for _, f := range engine.CodeOf(p).Funcs {
		n[f.Name]++
	}
	if n["tag"] != 3 || n["method"] != 2 {
		t.Fatalf("unexpected specializations: %v", n)
	}
}

const assertionResults = `
type Row struct { A,B,C,D int }
type Other Row

func Frame(n int) int {
 var x any = Row{A:1}
 sum := 0
 for i:=0; i<n; i++ {
  if _,ok := (x.(Row)); ok { sum++ }
  if _,ok := x.(Other); ok { sum-- }
  switch x.(type) { case Other: sum--; case Row: sum++ }
 }
 return sum
}

var calls int
func once(x any) any { calls++; return x }
func check() int {
 calls=0
 var x any=Row{A:7}
 var _,ok=once(x).(Row)
 if !ok {return -1}
 a,ok:=x.(Row)
 if !ok || a.A!=7 {return -2}
 _,ok=once(x).(Other)
 if ok {return -3}
 b,ok:=x.(Other)
 if ok || b.A!=0 {return -4}
 switch v:=once(x).(type){ case Row,Other: if v.(Row).A!=7 {return -5}; default: return -6 }
 switch v:=once(x).(type){ case Row: if v.A!=7 {return -7}; default: return -8 }
 switch once(nil).(type){ case Row: return -9; case nil: }
 return calls
}
func miss(x any) bool { _,ok:=x.(Row); return ok }
func fault(x any) { _=x.(Row) }
`

func TestDiscardedRecordAssertion(t *testing.T) {
	for _, p := range statePrograms(t, assertionResults) {
		bind := bindProgram(t, p)
		for _, budget := range []int{1, engine.DefaultBudget} {
			if v, e := invokeGoParity(bind("check"), budget); e != nil || v.Int() != 5 {
				t.Fatal(v, e)
			}
		}
		f := bind("Frame")
		allocs := func(n int) float64 {
			return testing.AllocsPerRun(4, func() {
				v, e := f.Call(engine.Int(n))
				if e != nil || v.Int() != 2*n {
					t.Fatal(v, e)
				}
			})
		}
		if one, many := allocs(1), allocs(64); many > one+1 {
			t.Errorf("discarded records allocated per iteration: %.0f to %.0f", one, many)
		}
	}
}

func TestDiscardedAssertionObservers(t *testing.T) {
	for _, p := range statePrograms(t, assertionResults) {
		bind := bindProgram(t, p)
		miss := bind("miss")
		var faults []engine.PanicInfo
		engine.State(miss).Instance.SetPanic(func(d *engine.PanicInfo) { faults = append(faults, *d) })
		for _, debug := range []bool{false, true} {
			if debug {
				engine.State(miss).Instance.SetDebug(func(engine.DebugInfo) {})
			}
			faults = nil
			if v, e := invokeGoParity(miss, 1, engine.Any(nil)); e != nil || v.Bool() {
				t.Fatal(v, e)
			}
			if len(faults) != 1 || !faults[0].CommaOK || faults[0].Function != "miss" || !strings.Contains(faults[0].Message(), "is nil") {
				t.Fatal(faults)
			}
			if _, e := invokeGoParity(bind("fault"), 1, engine.Any(42)); e == nil || !strings.Contains(e.Error(), "is int, not main.Row") {
				t.Fatal(e)
			}
		}
	}
}

func BenchmarkDiscardedRecordAssertion(b *testing.B) {
	_, f := blockInstance(b, "package main\n"+assertionResults)
	b.ReportAllocs()
	for b.Loop() {
		if v, e := f.Call(engine.Int(1024)); e != nil || v.Int() != 2048 {
			b.Fatal(v, e)
		}
	}
}

const localRecords = `
type Item struct{ N int; A [2]int }
func makeItem(n int) Item {return Item{N:n}}
func extract(x any) Item {return x.(Item)}
func touch(v Item) int {v.N++; return v.N}
func local(x any)int{
 a,ok:=x.(Item)
 if !ok{return -1}
 b:=x.(Item)
 c:=Item{N:3}
 d:=makeItem(4)
 return a.N+b.N+c.N+d.N
}
func check() bool {
 var x any=Item{N:1}
 a,ok:=x.(Item)
 if !ok {return false}
 a.A[0]=3
 a.N=7
 b:=extract(x)
 if b.A[0]!=0 || b.N!=1 || touch(x.(Item))!=2 || local(x)!=9 {return false}
 c,ok:=any(2).(Item)
 if ok || c.N!=0 {return false}
 c.N=42
 d,ok:=any(2).(Item)
 if ok || d.N!=0 {return false}
 e:=a
 a.N=8
 return e.N==7 && x.(Item).N==1
}
`

func TestLocalRecordTransfer(t *testing.T) {
	for _, p := range statePrograms(t, localRecords) {
		for _, name := range []string{"extract", "local"} {
			for _, in := range compiledFunc(p, name).Code {
				if in.Op == engine.OpCopyRecord {
					t.Errorf("%s copied a private result", name)
				}
			}
		}
		for _, budget := range []int{1, engine.DefaultBudget} {
			if v, e := invokeGoParity(bindProgram(t, p)("check"), budget); e != nil || !v.Bool() {
				t.Fatal(v, e)
			}
		}
	}
}

const leafSource = `
 type Vec2 struct{X,Y float64}
 func(v Vec2) LenSq()float64{return v.X*v.X+v.Y*v.Y}
 func(v Vec2) Get()float64{return v.X}
 func(v Vec2) Mutate()float64{v.X=9;return v.X}
 func(v *Vec2) Ptr()float64{return v.X}
 func sq(x int)int{return x*x}
 func div(x int)int{return 12/x}
 func cond(x int)int{if x>1{return x};return 0}
 func def(x int)int{defer sq(x);return x}
 func wide(x int)int{return x*x+x*x+x*x+x}
 func times(x int)func()int{return func()int{return x*x}}
 func add(x int)int{y:=x;return y+1}
 func run()float64{
  v:=Vec2{3,4}
  a:=v.LenSq()
  b:=v.Get()
  return a+b+v.Mutate()+v.X
 }
 func sum()int{return add(sq(2))+add(sq(3))}
 func norm(n int)float64{v:=Vec2{3,4};s:=0.;for i:=0;i<n;i++{s+=v.LenSq()};return s}
 type Gate struct{ on bool }
 func (g *Gate) Open()bool{return g.on}
 type State struct{g Gate;n int}
 func (s *State) Add(i int){if s==nil||!s.g.Open(){s.n+=i}}
 func (g *Gate) Close(){if g.on{g.on=false}}
 func guarded()int{
  var s State
  s.Add(1)
  s.g.on=true
  s.Add(8)
  s.g.Close()
  s.g.Close()
  s.Add(2)
  return s.n
 }
 func pointer()float64{v:=&Vec2{X:3};a:=v.Ptr();v.X=42;return v.Ptr()-a}
 func nilRead()float64{var v *Vec2;return v.Ptr()}
 func dyn(g func(int)int)int{return g(6)}
 func choose()int{return dyn(sq)+dyn(add)}
`

// Measure warmed calls within a single scheduler quantum. Crossing a
// budget boundary can legitimately force an unfused call to allocate.
func checkPlanAllocations(t *testing.T, name string, run func(int)) {
	t.Helper()
	allocs := func(n int) float64 {
		return testing.AllocsPerRun(10, func() { run(n) })
	}
	if small, large := allocs(4), allocs(64); large > small {
		t.Errorf("%s allocations grew from %g to %g", name, small, large)
	}
}

func TestLeafPlan(t *testing.T) {
	for _, p := range statePrograms(t, leafSource) {
		allowed := map[string]bool{"LenSq": true, "Ptr": true, "Open": true, "Get": true, "sq": true, "add": true}
		for _, fn := range engine.CodeOf(p).Funcs {
			if (fn.Name == "Add" || fn.Name == "Close") && fn.GuardExit == nil {
				t.Errorf("missing guard for %s: %v", fn.Name, fn.Code)
			}
			plan := fn.Leaf
			if want := allowed[fn.Name]; (plan != nil) != want || (fn.FastKind == engine.FastLeaf) != want {
				t.Fatalf("%s: want leaf=%t, fastKind=%d, plan=%+v", fn.Name, want, fn.FastKind, plan)
			}
			if fn.Name == "LenSq" && (!plan.Borrow || len(plan.Fields) != 2 || len(plan.Ops) != 3) {
				t.Fatal(plan)
			}
			if fn.Name == "add" && len(plan.Ops) != 1 {
				t.Fatal(plan)
			}
		}
		bind := bindProgram(t, p)
		norm := bind("norm")
		checkPlanAllocations(t, "borrowed value receiver", func(n int) {
			if v, e := norm.Call(engine.Int(n)); e != nil || v.Float() != 25*float64(n) {
				t.Fatal(v, e)
			}
		})
		if v, e := bind("choose").Call(); e != nil || v.Int() != 43 {
			t.Fatal(v, e)
		}
		calls := 0
		gate := bind("guarded")
		if v, e := gate.Call(); e != nil || v.Int() != 3 {
			t.Fatal(v, e)
		}
		engine.State(gate).Instance.SetFuncHookFor([]string{"Open"}, func(engine.DebugInfo) { calls++ }, nil)
		if v, e := gate.Call(); e != nil || v.Int() != 3 || calls != 3 {
			t.Fatal(v, e, calls)
		}
		engine.State(gate).Instance.SetFuncHook(nil, nil)
		if v, e := bind("pointer").Call(); e != nil || v.Float() != 39 {
			t.Fatal(v, e)
		}
		if _, e := bind("nilRead").Call(); e == nil {
			t.Fatal("nil receiver succeeded")
		}
		run := bind("run")
		for range 2 {
			if v, e := run.Call(); e != nil || v.Float() != 40 {
				t.Fatal(v, e)
			}
		}
		enters, returns, steps := 0, 0, 0
		engine.State(run).Instance.SetFuncHook(func(d engine.DebugInfo) { enters++ }, func(d engine.DebugInfo) { returns++ })
		engine.State(run).Instance.SetDebug(func(d engine.DebugInfo) {
			if d.Function == "LenSq" {
				steps++
			}
		})
		if v, e := run.Call(); e != nil || v.Float() != 40 || enters != 4 || returns != 4 || steps != 8 {
			t.Fatal(v, e, enters, returns, steps)
		}
	}
}

// Record host effects between suspensions as well as the exact stack
// at each cut. A callback moved across a budget boundary is observable.
type leafTrace struct {
	events []string
	pcs    []uintptr
	result any
	fault  string
}

func (s *leafTrace) run(f *engine.Func, budget int, args ...engine.Value) leafTrace {
	*s = leafTrace{}
	f.Budget = budget
	v, err := f.Call(args...)
	for err == engine.ErrBudget {
		s.events = append(s.events, "suspend")
		for _, fr := range f.Stack() {
			s.pcs = append(s.pcs, fr.PC)
		}
		s.pcs = append(s.pcs, 0)
		v, err = f.Resume()
	}
	if err != nil {
		s.fault = err.Error()
	} else {
		s.result = v.Interface()
	}
	return *s
}

// The same original instruction must suspend at every cut, even when
// the next call window was allocated by an earlier invocation.
func TestLeafBudget(t *testing.T) {
	const singleTargets = `
    func shifted() int { return add(4)+add(6) }
    func squares() int { s:=0; for i:=0;i<8;i++ { s+=sq(i) };return s }
    `
	const src = "package main\n" + leafSource + guardedFieldSource + singleTargets
	plain, err := Compile("state.go", src, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range engine.CodeOf(plain).Funcs {
		fn.ExecutionPlan = engine.ExecutionPlan{}
	}
	var trace leafTrace
	for _, p := range programVariants(t, src) {
		for _, name := range []string{"run", "sum", "choose", "fields", "pointer", "guarded", "shifted", "squares"} {
			if name == "shifted" || name == "squares" {
				fn := compiledFunc(p, name)
				if !fn.Scalar || fn.WordNext == nil || fn.WordNext.Leaf == nil || len(fn.WordNext.Leaf.Ops) != 1 {
					t.Fatalf("%s: missing single-operation scalar target", name)
				}
			}
			fast, slow := bindProgram(t, p)(name), bindProgram(t, plain)(name)
			for n := 1; n <= 32; n++ {
				got, want := trace.run(fast, n), trace.run(slow, n)
				if got.fault != "" || !reflect.DeepEqual(got, want) {
					t.Fatalf("%s budget %d: %+v and %+v", name, n, got, want)
				}
			}
		}
	}
}

const guardedFieldSource = `
 type Row struct { ID int; Data any }
 type Other struct { ID int; Data any }
 func field(x any) any {
  if v, ok := x.(Row); ok { return v.Data }
  return x
 }
 func makeRow() []any { return []any{Row{1, 42}} }
 func unchanged(x any) bool { return field(x)==x }
 func fields() int {
  r := Row{1, 21}
  var x any = r
  r.Data = 19
  a := field(x).(int)
  b := field(Other{2, 7}).(Other).Data.(int)
  if field(nil) != nil { return -1 }
  return a + b + field(14).(int)
 }
`

func TestGuardedField(t *testing.T) {
	for _, p := range statePrograms(t, guardedFieldSource) {
		plan := compiledFunc(p, "field").Leaf
		if plan == nil || plan.Guard == nil || plan.Result != 1 {
			t.Fatalf("field plan: %+v", plan)
		}
		bind := bindProgram(t, p)
		foreign, err := bindProgram(t, p)("makeRow").Call()
		if err != nil {
			t.Fatal(err)
		}
		unchanged := bind("unchanged")
		for range 2 {
			if got, err := unchanged.Call(engine.Any(foreign.Anys()[0])); err != nil || !got.Bool() {
				t.Fatal(got, err)
			}
		}
		run := bind("fields")
		if got, err := run.Call(); err != nil || got.Int() != 42 {
			t.Fatal(got, err)
		}
		failures := 0
		engine.State(run).Instance.SetPanic(func(info *engine.PanicInfo) {
			if !info.CommaOK || info.Function != "field" {
				t.Fatal(info)
			}
			failures++
		})
		if got, err := run.Call(); err != nil || got.Int() != 42 || failures != 3 {
			t.Fatal(got, err, failures)
		}
	}
}
