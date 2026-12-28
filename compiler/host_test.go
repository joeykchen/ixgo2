package compiler

import (
	"bytes"
	"go/types"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/gofront"
	hostabi "github.com/joeykchen/ixgo2/internal/host"
	"github.com/joeykchen/ixgo2/internal/typekey"
	"github.com/joeykchen/ixgo2/runtime"
)

// Use the same bindings to check plans before and after linking an image.
func hostPrograms(t *testing.T, name, src string, bindings engine.Bindings) (*engine.Program, *engine.Program) {
	t.Helper()
	p, err := Compile(name, src, bindings)
	if err != nil {
		t.Fatal(err)
	}
	return p, relinkHostProgram(t, p, bindings)
}

func relinkHostProgram(t *testing.T, p *engine.Program, bindings engine.Bindings) *engine.Program {
	t.Helper()
	wire, err := runtime.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	q, err := (runtime.LoadOptions{}).LoadBytecode(wire, bindings)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// These fixtures give each method a distinct name.
func namedPlan(t *testing.T, plans []engine.FunctionPlan, name string) engine.FunctionPlan {
	t.Helper()
	for _, plan := range plans {
		if plan.Name == name {
			return plan
		}
	}
	t.Fatalf("no plan for %s", name)
	return engine.FunctionPlan{}
}

// The player derives both wire identities without linking go/types.
// Image calls include the layout of concrete named values.
func TestNativeSignatureIdentity(t *testing.T) {
	type Count int
	type Row struct{ N int }
	layout := strings.NewReplacer(".Count", ".Count<int>", ".Row", ".Row<struct N int>")
	for _, typ := range []reflect.Type{
		reflect.TypeFor[func()](),
		reflect.TypeFor[func(int, ...any) (int, error)](),
		reflect.TypeFor[func([]any, map[string]any) any](),
		reflect.TypeFor[func(*int, [4]byte, [][]string, chan<- int, <-chan bool) chan string](),
		reflect.TypeFor[func(Count, *Row) Row](),
		reflect.TypeFor[func(func(...int) int) func(int) (string, error)](),
		reflect.TypeFor[func(*[]Count, func(map[string]Count) <-chan int) func(...[]int)](),
	} {
		sig := newImportedNames().signature(typ, nil)
		if got, want := engine.NativeSignature(typ, hostabi.ImageCall), layout.Replace(sig.String()); got != want {
			t.Errorf("%v: host signature %q, want %q", typ, got, want)
		}
		if got, want := engine.NativeSignature(typ, hostabi.CallbackKey), typekey.Of(sig); got != want {
			t.Errorf("%v: callback key %q, want %q", typ, got, want)
		}
	}
}

func TestCallbackKeyIdentity(t *testing.T) {
	alias := types.NewAlias(types.NewTypeName(0, nil, "Number", nil), types.Typ[types.Int])
	named := func(path string) types.Type {
		obj := types.NewTypeName(0, types.NewPackage(path, "same"), "Number", nil)
		return types.NewNamed(obj, types.Typ[types.Int], nil)
	}
	key := func(t types.Type) string {
		return typekey.Of(types.NewSlice(types.NewPointer(t)))
	}
	if key(alias) != key(types.Typ[types.Int]) || key(named("one/same")) == key(named("two/same")) {
		t.Fatal("lost nested alias or package identity")
	}

	// Fix the wire spelling independently of either type traversal.
	for typ, want := range map[reflect.Type]string{
		reflect.TypeFor[func(func([]int))]():                      "func(func([]int,)(),)()",
		reflect.TypeFor[func(func(...int))]():                     "func(func...([]int,)(),)()",
		reflect.TypeFor[func(chan int, chan<- int, <-chan int)](): "func(chan0 int,chan1 int,chan2 int,)()",
		reflect.TypeFor[func([3]byte) any]():                      "func([3]uint8,)(interface{},)",
	} {
		sig := newImportedNames().signature(typ, nil)
		if got, native := typekey.Of(sig), engine.NativeSignature(typ, hostabi.CallbackKey); got != want || native != want {
			t.Errorf("%v: compiler %q, runtime %q, want %q", typ, got, native, want)
		}
	}
}

func TestHostDeclarationReuse(t *testing.T) {
	signatures := make(map[hostSignature]*types.Signature)
	var names importedNames
	add := func(n int) int { return n + 1 }
	mul := func(n int) int { return n * 14 }
	first, err := names.bindFunc("add", add, signatures)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := names.bindFunc("other", func() int { return 0 }, signatures); err != nil {
		t.Fatal(err)
	}
	second, err := names.bindFunc("mul", mul, signatures)
	if err != nil || second.signature == nil || first.signature != second.signature {
		t.Fatalf("same signature was not reused: %v", err)
	}
	if _, err := names.bindFunc("bad", (func(int) int)(nil), signatures); err == nil {
		t.Fatal("accepted a nil function with the previous signature")
	}
	spec := runtime.HostFunc[func(int) int](func(f runtime.CallFrame) { f.SetInt(0, f.Int(0)) })
	static, err := names.bindFunc("static", spec, signatures)
	if err != nil || static.ABI == first.ABI || static.signature == first.signature {
		t.Fatalf("adapter type crossed an ABI boundary: %v", err)
	}

	const src = `package main; func run() int { return mul(add(2)) }`
	p, err := Compile("bindings.go", src, engine.Bindings{"add": add, "mul": mul})
	if err != nil {
		t.Fatal(err)
	}
	q := relinkHostProgram(t, p, engine.Bindings{
		"add": func(n int) int { return n + 4 },
		"mul": func(n int) int { return n * 11 },
	})
	for prog, want := range map[*engine.Program]int{p: 42, q: 66} {
		if v, err := bindProgram(t, prog)("run").Call(); err != nil || v.Int() != want {
			t.Fatalf("call=%v err=%v want %d", v, err, want)
		}
	}
}

func TestDirectAdapter(t *testing.T) {
	type custom func(string) string
	for typ, want := range map[reflect.Type]bool{
		nil:                                       false,
		reflect.TypeFor[int]():                    false,
		reflect.TypeFor[custom]():                 false,
		reflect.TypeFor[func(string) string]():    true,
		reflect.TypeFor[func(any, int) any]():     true,
		reflect.TypeFor[func(int, int) int]():     true,
		reflect.TypeFor[func(...string) string](): true,
		reflect.TypeFor[func(...any) string]():    false, // boxed only
		reflect.TypeFor[func([]string) string]():  false,
	} {
		if got := HasDirectAdapter(typ); got != want {
			t.Errorf("%v: direct = %t, want %t", typ, got, want)
		}
	}
}

func TestNativeStruct(t *testing.T) {
	const src = `package main
	import "codec"
	func reject(any) bool
	type Item struct { hidden [1]int; N int "key:\"n\"" }
	type Row struct { List []Item; Last [1]Item }
	type Loop struct { Next []Loop }
	func Run() int {
		if !reject(Loop{}) || !reject(struct{ Item }{}) { return -1 }
		r := codec.Project(Row{}).(Row)
		return r.List[0].N + r.Last[0].N + r.Last[0].hidden[0]
	}`
	type item = struct {
		N int `key:"n"`
	}
	type row = struct {
		List []item
		Last [1]item
	}
	bindings := engine.Bindings{
		"codec": engine.SourcePackage{"codec.go": "package codec; func Project(v any) any { return v }"},
		"reject": engine.HostFunc[func(any) bool](func(f engine.CallFrame) {
			_, _, err := engine.NativeStruct(f.Any(0), nil)
			f.SetBool(0, err != nil)
		}),
		"codec.Project": engine.HostFunc[func(any) any](func(f engine.CallFrame) {
			if _, err := engine.NativeValue(f.Any(0), nil); err == nil {
				t.Fatal("ordinary native conversion dropped private fields")
			}
			var named []string
			typ, box, err := engine.NativeStruct(f.Any(0), func(_, name string, _ reflect.Type) reflect.Type {
				named = append(named, name)
				return nil
			})
			if err != nil || typ != reflect.TypeFor[row]() || !slices.Equal(named, []string{"Item", "Row"}) {
				t.Fatalf("NativeStruct returned %v, names %v, error %v", typ, named, err)
			}
			f.SetAny(0, box(row{List: []item{{11}}, Last: [1]item{{31}}}))
		}),
	}
	p, q := hostPrograms(t, "struct.go", src, bindings)
	for _, prog := range []*engine.Program{p, q} {
		if v, err := bindProgram(t, prog)("Run").Call(); err != nil || v.Int() != 42 {
			t.Fatal(v, err)
		}
	}
}

func TestHostCallPlansAfterReload(t *testing.T) {
	const src = `package main
	import "time"
	func Hold()
	func Later() { Hold(); <-time.After(0) }
	func Run(a, b int) int { report(join(b, a)); return join(a, b) }`
	var reported int
	h := engine.Bindings{
		"Hold":   runtime.Await(func() <-chan struct{} { return nil }),
		"join":   func(a, b int) int { return 10*a + b },
		"report": engine.Procedure{Signature: reflect.TypeFor[func(int)](), Invoke: func(args ...any) { reported = args[0].(int) }},
	}
	p, err := Compile("plans.go", src, h)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := runtime.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	h["join"] = engine.HostFunc[func(int, int) int](func(f engine.CallFrame) {
		f.SetInt(0, 100*f.Int(0)+f.Int(1))
	})
	q, err := (Options{}).LoadBytecode(wire, h)
	if err != nil {
		t.Fatal(err)
	}
	for i, fn := range engine.CodeOf(p).Funcs {
		plans := engine.CodeOf(q).Funcs[i].CallPlans
		if len(plans) != len(fn.CallPlans) || len(plans) != len(fn.Calls) {
			t.Fatalf("call count changed for %s", fn.Name)
		}
		for j, before := range fn.CallPlans {
			after := plans[j]
			if before.In != after.In || before.Out != after.Out {
				t.Errorf("%s: compiled widths (%d,%d), reloaded (%d,%d)", before.Origin.Name, before.In, before.Out, after.In, after.Out)
			}
		}
	}
	if again, err := runtime.MarshalBytecode(q); err != nil || !bytes.Equal(wire, again) {
		t.Fatalf("rebinding changed image: %v", err)
	}
	for prog, want := range map[*engine.Program][2]int{p: {42, 24}, q: {402, 204}} {
		reported = 0
		got, err := bindProgram(t, prog)("Run").Call(engine.Int(4), engine.Int(2))
		if err != nil || got.Int() != want[0] || reported != want[1] {
			t.Fatal(got, reported, err)
		}
	}
}

const hostChainSource = `package main
type Packet struct { data any }
type Other struct { data any }
type Reader struct { key any }
func (r *Reader) get(i int) Packet {return Packet{fetch(r.key,i)}}
func (p Packet) code() int {return count(p.data)}
func unbox(i int) int {r:=Reader{40};return r.get(i).code()}
func raw(x any) any {if p,ok:=x.(Packet);ok{return p.data};return x}
func other(x any) any {if p,ok:=x.(Other);ok{return p.data};return x}
func projected(k any, i int) Packet {return Packet{fetch(other(k),i)}}
func nested(i int) int {return projected(Other{40},i).code()}
func match(a,b any) int {return check(raw(a),raw(b))}
func (r *Reader) check(x any) int {return check(r.key,raw(x))}
func mismatched(a,b any) int {return check(other(a),other(b))}
func unguarded(a,b any) int {return check(a,raw(b))}
func replace(a,b any) int {a=b;return check(raw(a),raw(b))}
func run(i int) int {r:=Reader{40};return match(r.get(i),2)}
func read(i int) int {r:=Reader{40};return r.check(r.get(i))}
func changed(i int) int {r:=Reader{40};return replace(r.get(i),3)}
func wrong(i int) int {r:=Reader{40};return mismatched(r.get(i),2)}
func escape(i int) int {r:=Reader{40};return unguarded(r.get(i),2)}
func dynamic(i int,b any) int {r:=Reader{40};return match(r.get(i),b)}
func badRead(i int) int {var r *Reader;return match(r.get(i),2)}
func badCheck(i int) int {var r *Reader;s:=Reader{1};return r.check(s.get(i))}
func caught(i int)(n int){defer func(){if recover()!=nil{n=77}}();return run(i)}
`

func TestHostChain(t *testing.T) {
	t.Run("direct", func(t *testing.T) { checkChain(t, true) })
	t.Run("adapter", func(t *testing.T) { checkChain(t, false) })
}
func checkChain(t *testing.T, direct bool) {
	var f *engine.Func
	var depths []int
	var trace leafTrace
	fetch := func(key any, i int) any {
		depths = append(depths, len(engine.State(f).Frames))
		trace.events = append(trace.events, "fetch")
		switch {
		case i < 0:
			panic("producer")
		case i == 10:
			engine.State(f).Instance.Abort()
			return nil
		}
		return key.(int) + i
	}
	check := func(x, y any) int {
		depths = append(depths, len(engine.State(f).Frames))
		trace.events = append(trace.events, "check")
		if x == 44 {
			panic("consumer")
		}
		return x.(int) + y.(int)
	}
	h := engine.Bindings{"fetch": fetch, "check": check, "count": engine.HostFunc[func(any) int](func(c engine.CallFrame) { c.SetInt(0, check(c.Any(0), 2)) })}
	if !direct {
		h["fetch"] = engine.HostFunc[func(any, int) any](func(c engine.CallFrame) { c.SetAny(0, fetch(c.Any(0), c.Int(1))) })
		h["check"] = engine.HostFunc[func(any, any) int](func(c engine.CallFrame) { c.SetInt(0, check(c.Any(0), c.Any(1))) })
	}
	p, q := hostPrograms(t, "packet.go", hostChainSource, h)
	for _, prog := range []*engine.Program{p, q} {
		plans := prog.ExplainPlan()
		for _, tc := range []struct {
			name string
			want bool
		}{
			{"run", true}, {"unbox", true}, {"read", true}, {"nested", true},
			{"badRead", true}, {"badCheck", true}, {"wrong", false},
			{"dynamic", false}, {"changed", false}, {"escape", false},
		} {
			fn := plans[engine.CodeOf(prog).Names[tc.name]]
			if (fn.HostChains > 0) != tc.want {
				t.Errorf("want host chain %t: %+v", tc.want, fn)
			}
		}
		f = bindProgram(t, prog)("run")
		for _, hook := range []string{"", "raw", "get", "match"} {
			want := []int{1, 1}
			if hook != "" {
				engine.State(f).Instance.SetFuncHookFor([]string{hook}, func(engine.DebugInfo) {}, nil)
				if hook == "get" {
					// Watching only the producer disables the chain while the
					// unselected consumer leaf still elides its own frame.
					want = []int{2, 1}
				} else {
					want = []int{2, 2}
				}
			}
			for range 2 {
				depths = nil
				if v, e := f.Call(engine.Int(0)); e != nil || v.Int() != 42 {
					t.Fatal(v, e)
				}
			}
			if !slices.Equal(depths, want) {
				t.Errorf("%s depths %v, want %v", hook, depths, want)
			}
		}
		f = bindProgram(t, prog)("nested")
		seen := 0
		engine.State(f).Instance.SetFuncHookFor([]string{"other"}, func(engine.DebugInfo) { seen++ }, nil)
		if v, e := f.Call(engine.Int(0)); e != nil || v.Int() != 42 || seen != 1 {
			t.Fatalf("nested projection: %v, %v, hooks=%d", v, e, seen)
		}
		f = bindProgram(t, prog)("changed")
		if v, e := f.Call(engine.Int(2)); e != nil || v.Int() != 6 {
			t.Fatal(v, e)
		}
		f = bindProgram(t, prog)("run")
		trace.events = nil
		if _, e := f.Call(engine.Int(10)); e != nil || !slices.Equal(trace.events, []string{"fetch"}) {
			t.Fatal(trace.events, e)
		}
	}
	for _, fn := range engine.CodeOf(q).Funcs {
		fn.Exec = nil
	}
	for _, name := range []string{"run", "unbox", "read", "badRead", "badCheck", "caught", "nested"} {
		a, b := bindProgram(t, p)(name), bindProgram(t, q)(name)
		for _, x := range []int{0, -1, 4} {
			for n := 1; n <= 55; n++ {
				f = a
				got := trace.run(f, n, engine.Int(x))
				f = b
				want := trace.run(f, n, engine.Int(x))
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("%s(%d) budget %d: %+v and %+v", name, x, n, got, want)
				}
			}
		}
	}
}

const hostLeafSource = "package main\n" + guardedFieldSource + `
type Cell struct { Data any }
func read(a,b *Cell,n int) int { return combine(a.Data,b.Data,n) }
func forward(n int,a,b *Cell) int { return read(a,b,n) }
func empty(int) {}
func run(n int) int {
 a,b:=Cell{3},Cell{1}
 empty(n)
 return forward(n,&a,&b)
}
func broken() int { return forward(1,&Cell{2},nil) }
func recoverHost() (n int) {
 defer func(){if recover()!=nil {n=42}}()
 return run(-1)
}
func projected(x any, p *Cell, n int) int {
 y:=p.Data // The read can fault before the guard runs.
 return combine(field(x),y,n)
}
func recoverRead() (n int) {
 projected(1,&Cell{2},0) // Grow the register window before the fault.
 defer func(){if recover()!=nil {n=run(42)}}()
 return projected(1,nil,0)
}
func repeated(x any,n int) int { return combine(field(x),field(x),n) }
func duplicate(x,y any,n int) int {
 v:=field(x)
 field(y) // A hit still costs one more unit than a miss on x.
 return combine(v,v,n)
}
func duplicateGuard() int { return run(duplicate(1,Row{},42)) }
func reverse(a,b *Cell,n int) int {
 x,y:=a.Data,b.Data
 return combine(y,x,n)
}
`

func hostLeafPrograms(t *testing.T, invoke engine.HostInvoker) (*engine.Program, *engine.Program) {
	t.Helper()
	h := engine.Bindings{"combine": engine.HostSpec{GoFunc: (func(any, any, int) int)(nil), Invoke: invoke}}
	return hostPrograms(t, "adapter.go", hostLeafSource, h)
}

func TestHostLeaf(t *testing.T) {
	var f *engine.Func
	var depths []int
	p, q := hostLeafPrograms(t, func(c engine.CallFrame) {
		depths = append(depths, len(engine.State(f).Frames))
		c.SetInt(0, 10*c.Any(0).(int)+c.Any(1).(int)+c.Int(2))
	})
	for _, prog := range []*engine.Program{p, q} {
		for _, name := range []string{"forward", "read", "empty", "projected", "repeated", "reverse"} {
			fn := compiledFunc(prog, name)
			if (fn.HostLeaf == nil) != (name == "reverse") {
				t.Fatalf("%s plan %+v, code %v", name, fn.HostLeaf, fn.Code)
			}
		}
		depths = nil
		f = bindProgram(t, prog)("run")
		var leaves []string
		for i := range 3 {
			if i == 2 {
				engine.State(f).Instance.SetFuncHook(nil, func(d engine.DebugInfo) { leaves = append(leaves, d.Function) })
			}
			if got, err := f.Call(engine.Int(11)); err != nil || got.Int() != 42 {
				t.Fatal(got, err)
			}
		}
		if !slices.Equal(depths, []int{3, 1, 3}) || !slices.Equal(leaves, []string{"empty", "read", "forward", "run"}) {
			t.Fatal(depths, leaves)
		}
	}
}

// Compare every suspension and side effect on success, a nil second
// argument, an escaping host panic and recovery by a caller.
func TestHostLeafBudget(t *testing.T) {
	var trace leafTrace
	p, q := hostLeafPrograms(t, func(c engine.CallFrame) {
		trace.events = append(trace.events, "combine")
		if c.Int(2) < 0 {
			panic("adapter fault")
		}
		c.SetInt(0, c.Int(2))
	})
	for _, fn := range engine.CodeOf(q).Funcs {
		fn.FastKind = engine.FastNone
	}
	for _, tc := range []struct {
		name string
		args []engine.Value
	}{
		{"run", []engine.Value{engine.Int(42)}}, {"broken", nil}, {"run", []engine.Value{engine.Int(-1)}},
		{"recoverHost", nil}, {"recoverRead", nil}, {"duplicateGuard", nil},
	} {
		fast, slow := bindProgram(t, p)(tc.name), bindProgram(t, q)(tc.name)
		for n := 1; n <= 64; n++ {
			a, b := trace.run(fast, n, tc.args...), trace.run(slow, n, tc.args...)
			if !reflect.DeepEqual(a, b) {
				t.Fatalf("%s budget %d: %+v and %+v", tc.name, n, a, b)
			}
		}
	}
}

func TestHostLeafInterruption(t *testing.T) {
	var f *engine.Func
	p, _ := hostLeafPrograms(t, func(c engine.CallFrame) {
		switch c.Int(2) {
		case 1:
			panic("stop")
		case 2:
			engine.State(f).Instance.Abort()
		}
	})
	f = bindProgram(t, p)("run")
	if _, err := f.Call(engine.Int(0)); err != nil {
		t.Fatal(err)
	}
	f.PropagateHostPanics = true
	func() {
		defer func() {
			if v := recover(); v != "stop" {
				t.Fatalf("propagated %v", v)
			}
		}()
		f.Call(engine.Int(1))
	}()
	if got, err := f.Call(engine.Int(2)); err != nil || got.Interface() != nil || len(f.Stack()) != 0 {
		t.Fatal(got, err)
	}
}

func TestHostLeafWriteBack(t *testing.T) {
	const src = `package main
var i int
var x float64
var b bool
var s string
func setInt(p *int) { *p = nextInt() }
func setFloat(p *float64) { *p = nextFloat() }
func setBool(p *bool) { *p = nextBool() }
func setText(p *string) { *p = nextText() }
func setPair(p *int, a any, n int) { *p = pair(a, n) }
func runInt() { setInt(&i); setInt(&i) }
func runFloat() { setFloat(&x); setFloat(&x) }
func runBool() { setBool(&b); setBool(&b) }
func runText() { setText(&s); setText(&s) }
func runPair() { setPair(&i, nil, 0); setPair(&i, nil, 0) }`
	var f *engine.Func
	var depths []int
	next := func(stop bool) int {
		state := engine.State(f)
		depths = append(depths, len(state.Frames))
		if stop && len(depths) == 2 {
			state.Instance.Abort()
		}
		return len(depths)
	}
	p, q := hostPrograms(t, "store.go", src, engine.Bindings{
		"nextInt":   func() int { return next(false) },
		"nextFloat": func() float64 { return float64(next(false)) + 0.5 },
		"nextBool":  func() bool { return next(false) == 2 },
		"nextText":  func() string { return []string{"first", "second"}[next(true)-1] },
		"pair":      func(any, int) int { return next(true) },
	})
	for _, tc := range []struct {
		run, global string
		want        any
	}{
		{"runInt", "i", 2},
		{"runFloat", "x", 2.5},
		{"runBool", "b", true},
		// Abort the second host call on both the generic and pair paths.
		{"runText", "s", "first"},
		{"runPair", "i", 1},
	} {
		for _, prog := range []*engine.Program{p, q} {
			var wantUnits uint64
			// The first call grows the stack. Only the second can elide the setter.
			for _, path := range []struct {
				budget int
				frames []int
			}{{1, []int{2, 2}}, {engine.DefaultBudget, []int{2, 1}}} {
				depths = nil
				f = bindProgram(t, prog)(tc.run)
				var stats engine.ExecutionStats
				inst := engine.State(f).Instance
				inst.SetExecutionStats(&stats)
				_, err := invokeGoParity(f, path.budget)
				if path.budget == 1 {
					wantUnits = stats.Units
				} else if stats.Units != wantUnits {
					t.Errorf("%s: charged %d units, want %d", tc.run, stats.Units, wantUnits)
				}
				got, ok := inst.Global(tc.global)
				if err != nil || !ok || got.Interface() != tc.want || !slices.Equal(depths, path.frames) {
					t.Errorf("%s budget=%d: got %v, %v, depths %v; want %v, depths %v", tc.run, path.budget, got, err, depths, tc.want, path.frames)
				}
			}
		}
	}
}

func TestIndirectHostPanic(t *testing.T) {
	const src = `package main
var callback = fail
func run() { callback() }
`
	p, err := Compile("callback.go", src, engine.Bindings{"fail": func() { panic("stop") }})
	if err != nil {
		t.Fatal(err)
	}
	f := bindProgram(t, p)("run")
	// The first call has only the entry's registers. The second can reuse
	// the space allocated for the callback. Inspect the suspended frame
	// before resuming so a broken unwind cannot repeatedly fault on it.
	for range 2 {
		engine.State(f).Push(engine.State(f).Entry, 0, 0)
		left := engine.DefaultBudget
		if err := engine.ExecuteBatch(f, &left, new(engine.Value), nil); err != nil || len(engine.State(f).Frames) != 2 {
			t.Fatal(err, len(engine.State(f).Frames))
		}
		top := &engine.State(f).Frames[1]
		if top.Base+top.Fn.Size > len(engine.State(f).Regs) {
			t.Fatal("missing callback registers during unwinding")
		}
		_, err := f.Resume()
		if fault, ok := err.(*engine.PanicError); !ok || fault.Value != "stop" || fault.Function != "run" {
			t.Fatal(err)
		}
	}
}

func TestHostLeafRebind(t *testing.T) {
	const code = `package main
 func send(x,y int) int {return combine(y,x)}
 func run(x,y int) int {return send(x,y)}`
	spec := engine.HostSpec{GoFunc: (func(int, int) int)(nil), Invoke: func(engine.CallFrame) { panic("old binding") }}
	p, err := Compile("send.go", code, engine.Bindings{"combine": spec})
	if err != nil {
		t.Fatal(err)
	}
	var sites []engine.HostCallSite
	spec.Effect = engine.EffectPure
	spec.Invoke = func(f engine.CallFrame) {
		sites = append(sites, f.Site())
		f.SetInt(0, 10*f.Int(0)+f.Int(1))
	}
	q := relinkHostProgram(t, p, engine.Bindings{"combine": spec})
	if plan := compiledFunc(q, "send").HostLeaf; plan == nil || plan.Bound == nil {
		t.Fatal("missing prebound host adapter")
	}
	run := bindProgram(t, q)("run")
	for i := range 3 {
		if i == 2 {
			engine.State(run).Instance.SetFuncHook(func(engine.DebugInfo) {}, nil)
		}
		if v, e := run.Call(engine.Int(2), engine.Int(4)); e != nil || v.Int() != 42 {
			t.Fatal(v, e)
		}
	}
	if len(sites) != 3 || sites[0].Effect != engine.EffectPure || sites[0] != sites[1] || sites[0] != sites[2] {
		t.Fatal(sites)
	}
}

// Check register order, link-time rebinding, and the stop boundary in
// the same call site. A stop must not fall through to the second host.
func TestScalarBinaryHost(t *testing.T) {
	const src = `package main
 func diff(int,int)int
 func div(float64,float64)float64
 func run(n int,x float64)(int,float64){
  return diff(n,7),div(x,2.5)
 }`
	var stop func()
	var ints, floats int
	hosts := func(sign int) engine.Bindings {
		return engine.Bindings{
			"diff": func(x, y int) int {
				ints++
				if stop != nil {
					stop()
				}
				return sign * (x - y)
			},
			"div": func(x, y float64) float64 { floats++; return float64(sign) * x / y },
		}
	}
	p, err := Compile("host.go", src, hosts(1))
	if err != nil {
		t.Fatal(err)
	}
	q := relinkHostProgram(t, p, hosts(-1))
	for j, program := range []*engine.Program{p, q} {
		inst, err := program.New()
		if err != nil {
			t.Fatal(err)
		}
		f, err := inst.Bind("run")
		if err != nil || engine.State(f).Words == nil {
			t.Fatal("missing scalar host", err)
		}
		sign := 1 - 2*j
		stop = nil
		ints, floats = 0, 0
		for _, budget := range []int{1, engine.DefaultBudget} {
			got, err := invokeGoParity(f, budget, engine.Int(-8), engine.Float(10))
			if err != nil || got.Results()[0].Int() != sign*(-15) || got.Results()[1].Float() != float64(sign*4) {
				t.Fatal(got, err)
			}
		}
		stop = inst.Abort
		if _, err := f.Call(engine.Int(8), engine.Float(2)); err != nil || ints != 3 || floats != 2 {
			t.Fatal("stop", err, ints, floats)
		}
	}
}

// Verify store-back hostLeafs, guarded fieldSetters, multi-arg hostChains,
// and record box-bypass chains match unoptimized execution at every budget.
func TestHostStoreAndBoxChain(t *testing.T) {
	const src = `package main
type Cell struct { raw any }
func unwrap(v any) any {
	if c, ok := v.(Cell); ok {
		return c.raw
	}
	return v
}
func (c *Cell) set(x any) {
	if c != nil {
		c.raw = unwrap(x)
	}
}
type Bag struct { data any }
func (b *Bag) at(i int) Cell { return Cell{bagAt(b.data, i)} }
func (b *Bag) put(i int, v any) { bagPut(b.data, i, unwrap(v)) }
func (b *Bag) push(v any) { b.data = bagPush(b.data, unwrap(v)) }
func (b *Bag) drop(i int) { b.data = bagDrop(b.data, i) }
func run(n int) int {
	b := Bag{[]int{10, 20, 30}}
	var tmp Cell
	var nilCell *Cell
	nilCell.set(b.at(0))
	tmp.set(b.at(0))
	b.put(0, b.at(1))
	b.put(1, tmp)
	b.push(n)
	b.push(tmp)
	b.drop(2)
	return b.at(0).raw.(int)*1000 + b.at(1).raw.(int)*100 + b.at(2).raw.(int)*10 + b.at(3).raw.(int)
}
`
	h := engine.Bindings{
		"bagAt": func(v any, i int) any { return v.([]int)[i] },
		"bagPut": func(v any, i int, x any) {
			s := v.([]int)
			s[i] = x.(int)
		},
		"bagPush": func(v, x any) any { return append(v.([]int), x.(int)) },
		"bagDrop": func(v any, i int) any {
			s := v.([]int)
			return append(append([]int(nil), s[:i]...), s[i+1:]...)
		},
	}
	p, q := hostPrograms(t, "store_chain.go", src, h)
	for _, prog := range []*engine.Program{p, q} {
		plans := prog.ExplainPlan()
		for name, want := range map[string]string{"set": "setter", "put": "host-leaf", "push": "host-leaf", "drop": "host-leaf"} {
			if plan := namedPlan(t, plans, name); plan.FastPath != want {
				t.Errorf("want %s for %s: %+v", want, name, plan)
			}
		}
		if plans[engine.CodeOf(prog).Names["run"]].HostChains == 0 {
			t.Fatal("expected chains on run")
		}
		// The non-nil setter and each put and push must expose unwrap.
		run := bindProgram(t, prog)("run")
		seen := 0
		engine.State(run).Instance.SetFuncHookFor([]string{"unwrap"}, nil, func(engine.DebugInfo) { seen++ })
		if _, err := run.Call(engine.Int(7)); err != nil || seen != 5 {
			t.Fatalf("unwrap exits = %d, want 5, err = %v", seen, err)
		}
	}
	// Strip plans on q and verify exact budget parity across every step size.
	for _, fn := range engine.CodeOf(q).Funcs {
		fn.ExecutionPlan = engine.ExecutionPlan{}
	}
	var trace leafTrace
	for _, budget := range []int{1, 2, 3, 5, 11, 29, engine.DefaultBudget} {
		a, b := bindProgram(t, p)("run"), bindProgram(t, q)("run")
		got := trace.run(a, budget, engine.Int(7))
		want := trace.run(b, budget, engine.Int(7))
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("budget %d:\ngot  %+v\nwant %+v", budget, got, want)
		}
		if got.result != 20*1000+10*100+7*10+10 {
			t.Fatalf("budget %d result = %v", budget, got.result)
		}
	}
}

func TestHostChainAndGuardCall(t *testing.T) {
	const code = `package main

type box struct{ raw any }
type seq struct{ h any }
type guardState struct{ skip bool }
type runner struct {
	g    guardState
	data seq
	tags seq
	idx  int
	hits int
}

func unwrap(v any) any {
	if b, ok := v.(box); ok {
		return b.raw
	}
	return v
}
func (s *seq) at(i int) box { return box{hostAt(s.h, i)} }
func (s *seq) has(v any) bool { return hostHas(s.h, unwrap(v)) }
func eq(a, b any) bool { return hostEq(unwrap(a), unwrap(b)) }
func (g *guardState) isSkip() bool { return g.skip }
func (r *runner) noop(msg string) {
	if r.g.isSkip() {
		return
	}
	r.hits += len(msg)
}
func (r *runner) step(n int) int {
	sum := 0
	for k := 0; k < n; k++ {
		r.idx = k + 2
		r.noop("trace")
		if r.tags.has(r.data.at(r.idx - 2)) {
			sum += 10
		}
		if eq(r.data.at(r.idx - 1 - 1), "hit") {
			sum += 1
		}
	}
	return sum + r.hits
}
func run(skip bool, n int) int {
	r := &runner{g: guardState{skip: skip}, data: seq{h: hostSeq()}, tags: seq{h: hostTags()}}
	return r.step(n)
}
func runNil() (out int) {
	defer func() {
		if recover() != nil {
			out = -1
		}
	}()
	var r *runner
	return r.step(1)
}
`
	// Keep host values opaque. A raw []any requires element-by-element
	// conversion on every call, independent of the fused script adapters.
	type sequence []any
	h := engine.Bindings{
		"hostSeq":  engine.HostFunc[func() any](func(f engine.CallFrame) { f.SetAny(0, sequence{"hit", "miss", "hit", "other"}) }),
		"hostTags": engine.HostFunc[func() any](func(f engine.CallFrame) { f.SetAny(0, sequence{"hit"}) }),
		"hostAt": func(v any, i int) any {
			s := v.(sequence)
			return s[i%len(s)]
		},
		"hostHas": func(v, x any) bool {
			for _, item := range v.(sequence) {
				if item == x {
					return true
				}
			}
			return false
		},
		"hostEq": func(a, b any) bool { return a == b },
	}
	p, q := hostPrograms(t, "fused.go", code, h)
	for _, prog := range []*engine.Program{p, q} {
		plans := prog.ExplainPlan()
		step := namedPlan(t, plans, "step")
		if step.HostChains != 2 || step.GuardCalls != 1 {
			t.Fatalf("want two host chains and one guard call on step: %+v", step)
		}
		if run := plans[engine.CodeOf(prog).Names["run"]]; run.GuardCalls != 0 {
			t.Fatalf("unexpected guard call: %+v", run)
		}
		run := bindProgram(t, prog)("run")
		checkPlanAllocations(t, "guard and host chains", func(n int) {
			// Two of every four items match both predicates.
			if v, e := run.Call(engine.Bool(true), engine.Int(n)); e != nil || v.Int() != 11*(n/2) {
				t.Fatal(v, e)
			}
		})
	}
	// Strip plans on q and verify exact budget parity across step sizes.
	for _, fn := range engine.CodeOf(q).Funcs {
		fn.ExecutionPlan = engine.ExecutionPlan{}
	}
	var trace leafTrace
	for _, skip := range []bool{true, false} {
		for _, budget := range []int{1, 2, 3, 5, 7, 13, 29, engine.DefaultBudget} {
			a, b := bindProgram(t, p)("run"), bindProgram(t, q)("run")
			got := trace.run(a, budget, engine.Bool(skip), engine.Int(4))
			want := trace.run(b, budget, engine.Bool(skip), engine.Int(4))
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("skip=%v budget=%d:\ngot  %+v\nwant %+v", skip, budget, got, want)
			}
			expected := 22
			if !skip {
				expected += 20
			}
			if got.result != expected {
				t.Fatalf("skip=%v budget=%d result=%v want=%d", skip, budget, got.result, expected)
			}
		}
	}
	if v, err := bindProgram(t, p)("runNil").Call(); err != nil || v.Int() != -1 {
		t.Fatalf("runNil = %v, %v", v, err)
	}
}

func TestTwoSlotFrameCacheAndArrays(t *testing.T) {
	const code = `package main

func repeatUntil(cond func() bool, body func()) {
	for !cond() {
		body()
	}
}

func recurse(n int) int {
	if n <= 1 {
		return 1
	}
	return n + recurse(n-1)
}

func run(limit int) int {
	var ints [8]int
	var floats [4]float64
	var anys [4]any
	i := 0
	acc := 0
	repeatUntil(func() bool {
		if i > 0 && i%3 == 0 {
			acc += recurse(3)
		}
		return i >= limit
	}, func() {
		ints[i&7] = hostAdd(i, 1)
		floats[i&3] = float64(ints[i&7]) * 0.5
		anys[i&3] = ints[i&7]
		acc += ints[i&7] + int(floats[i&3]*2) + anys[i&3].(int)
		i++
	})
	// Trigger a recovered panic inside an alternating loop to verify cache cleanup.
	j := 0
	recovered := 0
	repeatUntil(func() bool { return j >= 2 }, func() {
		defer func() {
			if recover() != nil {
				recovered++
			}
		}()
		j++
		if j == 1 {
			panic("boom")
		}
	})
	return acc*10 + recovered
}
`
	h := engine.Bindings{
		"hostAdd": engine.HostFunc[func(int, int) int](func(f engine.CallFrame) {
			f.SetInt(0, f.Int(0)+f.Int(1))
		}),
	}
	p, q := hostPrograms(t, "cache_arr.go", code, h)
	// For limit=6:
	// i=0..5 -> ints[i]=1..6, each iteration adds 3*(i+1) -> 3*(1+2+3+4+5+6) = 63
	// cond checks i=0,1,2,3,4,5,6 -> i=3 and i=6 trigger recurse(3)=6 -> +12 -> acc=75
	// recovered = 1 -> 751
	for _, prog := range []*engine.Program{p, q} {
		reusable, direct := 0, 0
		for i, plan := range prog.ExplainPlan() {
			fn := engine.CodeOf(prog).Funcs[i]
			if len(fn.Captures) > 0 && fn.Reusable {
				reusable++
			}
			direct += plan.DirectHosts
		}
		if reusable < 2 || direct == 0 {
			t.Fatalf("reusable closures = %d, direct host calls = %d", reusable, direct)
		}
		for _, budget := range []int{1, 7, 53, engine.DefaultBudget} {
			f := bindProgram(t, prog)("run")
			f.Budget = budget
			v, err := f.Call(engine.Int(6))
			for err == engine.ErrBudget {
				v, err = f.Resume()
			}
			if err != nil || v.Int() != 751 {
				t.Fatalf("budget %d: got %v, %v; want 751", budget, v, err)
			}
		}
	}
}

func TestHostAnyMap(t *testing.T) {
	const code = `package main

func run(in map[string]any) map[string]any {
	if isNilMap(nil) != true || isNilMap(in) != false {
		return nil
	}
	in["tag"] = "script"
	mutateMap(in)
	out := makeHostMap()
	for k, v := range in {
		if k == "host" {
			out["copied"] = v
		}
	}
	return out
}
`
	h := engine.Bindings{
		"isNilMap": engine.HostFunc[func(map[string]any) bool](func(f engine.CallFrame) {
			f.SetBool(0, engine.HostMap[string, any](f, 0) == nil)
		}),
		"mutateMap": engine.HostFunc[func(map[string]any)](func(f engine.CallFrame) {
			m := engine.HostMap[string, any](f, 0)
			m["host"] = 99
			m["empty"] = nil
		}),
		"makeHostMap": engine.HostFunc[func() map[string]any](func(f engine.CallFrame) {
			engine.SetHostMap(f, 0, map[string]any{"init": true})
		}),
	}
	p, q := hostPrograms(t, "anymap.go", code, h)
	for _, prog := range []*engine.Program{p, q} {
		in := map[string]any{"seed": 1}
		v, err := bindProgram(t, prog)("run").Call(engine.MapValue(in))
		if err != nil {
			t.Fatal(err)
		}
		if in["tag"] != "script" || in["host"] != 99 {
			t.Fatalf("input map not mutated in place: %v", in)
		}
		if val, ok := in["empty"]; !ok || val != nil {
			t.Fatalf("nil entry missing: %v", in)
		}
		out := engine.MapFromValue[string, any](v)
		if out["init"] != true || out["copied"] != 99 {
			t.Fatalf("output map = %v", out)
		}
	}
}

func TestUnimportedBindings(t *testing.T) {
	fn := func(x int) int { return x + 1 }
	static := runtime.HostFunc[func(int) int](func(f runtime.CallFrame) { f.SetInt(0, f.Int(0)+1) })
	b := engine.Bindings{"unused.A": fn, "unused.B": static, "native.C": static, "native.D": fn, "local": fn}
	const plain = "package main; func f() int {return local(41)}"
	if _, err := Compile("test.go", plain, b); err != nil {
		t.Fatal(err)
	}
	invalidEffect := static
	invalidEffect.Effect = runtime.EffectCallbackOnce
	for name, bad := range (engine.Bindings{
		"unused.hidden":        fn,
		"unused.Not-Valid":     fn,
		"unused.Nil":           (func(int) int)(nil),
		"unused.BadEffect":     invalidEffect,
		"unused.NoInvoker":     runtime.HostFunc[func(int) int](nil),
		"unused.BadType":       runtime.HostFunc[func(*int)](func(runtime.CallFrame) {}),
		"runtime.NumGoroutine": fn,
		"bad-path.Name":        static,
		"unused.Mismatch":      runtime.LinkBinding{Default: fn, Target: func() {}},
	}) {
		b[name] = bad
		if _, err := Compile("test.go", plain, b); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("invalid unimported binding %q: %v", name, err)
		}
		delete(b, name)
	}
	b["middle"] = runtime.SourcePackage{"middle.go": `package middle
		import "native"
		var N int
		func init(){ N = native.D(native.C(39)) }
	`}
	p, q := hostPrograms(t, "test.go", `package main
		import "middle"
		func f() int { return local(middle.N) }
	`, b)
	for _, program := range []*engine.Program{p, q} {
		i, err := program.New()
		if err != nil {
			t.Fatal(err)
		}
		if got, err := i.CallOnce("f"); err != nil || got.Int() != 42 {
			t.Fatalf("transitive bindings: %v, %v", got, err)
		}
	}
}

func TestUnusedFunctionSelection(t *testing.T) {
	fn := func(int) int { return 42 }
	static := runtime.HostFunc[func(int) int](func(runtime.CallFrame) {})
	callback := runtime.HostFunc[func(func())](func(runtime.CallFrame) {})
	b := runtime.Bindings{
		"host.F": fn, "host.Static": static, "host.Visit": callback,
		"imported.F": fn, "local": fn, "host.Value": 1,
		"host.Linked":         runtime.LinkBinding{Default: fn, Target: fn},
		"host.Nil":            (func(int) int)(nil),
		"host.Invalid-Name":   static,
		"host.Broken":         runtime.HostFunc[func(int) int](nil),
		"host.private":        fn,
		"host/invalid-name.F": fn,
		"host/invalid-name.G": fn,
		"runtime.Other":       fn,
	}
	dst := runtime.Bindings{}
	inputs := &compileBindings{hosts: b, reached: gofront.Imports{"imported": 1}}
	if _, err := (libraries{}).addBindings(dst, inputs, nil); err != nil {
		t.Fatal(err)
	}
	for name := range b {
		_, kept := dst[name]
		want := name != "host.F" && name != "host.Static" && name != "host.Visit"
		if kept != want {
			t.Errorf("kept %q = %t", name, kept)
		}
	}
	if _, err := Compile("main.go", "package main", b); err == nil || !strings.Contains(err.Error(), "host.Broken") {
		t.Fatalf("expected first error in lexical order, got %v", err)
	}
}

func TestCallbackWrappersOnDemand(t *testing.T) {
	calls := 0
	visit := func(f func()) { calls++; f() }
	h := runtime.Bindings{
		"lib.Visit":     visit,
		"unused":        visit,
		"unusedContext": runtime.HostFuncWithContext[func()](func(any, runtime.CallFrame) { t.Fatal("unexpected invocation") }),
	}
	const src = `package main
	import _ "unsafe"
	import "lib"
	//go:linkname linked lib.Visit
	func linked(f func())
	var n int
	var accept = lib.Visit
	func init(){linked(func(){n++})}
	func run() int {
		accept(func(){n+=10})
		lib.Visit(func(){n+=31})
		return n
	}
	`
	p, err := Compile("cb.go", src, h)
	if err != nil {
		t.Fatal(err)
	}
	q := relinkHostProgram(t, p, runtime.Bindings{"lib.Visit": visit})
	for _, prog := range []*engine.Program{p, q} {
		count := 0
		for _, f := range prog.ExplainPlan() {
			switch f.Name {
			case "lib.Visit":
				count++
			case "unused", "unusedContext":
				t.Fatalf("unexpected wrapper %q", f.Name)
			}
		}
		if count != 1 {
			t.Fatalf("got %d wrappers", count)
		}
		calls = 0
		f := bindProgram(t, prog)("run")
		if got, err := f.Call(); err != nil || got.Int() != 42 || calls != 3 {
			t.Fatal(got, err, calls)
		}
	}
}
