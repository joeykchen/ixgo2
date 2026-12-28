package host_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

type counterState struct{ n int }

func counterHandles() x.Bindings {
	return x.Bindings{
		"counter": x.SourcePackage{"access.go": `package counter
func (p *Counter) XgoNative() any {
	if p.native==nil {p.native=Make(p.Start)}
	return p.native
}
func (p *Counter) Reset(start int) int { p.native=Make(start); return 1 }
func (p *Counter) Twice(n int) {p.Add(n);p.Add(n)}
`},
		"counter.Base":    x.NativeHandle{},
		"counter.Counter": x.NativeHandle{Embed: "Base", Fields: []x.NativeField{{Name: "Start", Type: "int"}}, Methods: []x.NativeMethodSet{{Prefix: "Use", Names: []string{"Add", "Read", "Pair", "Unused"}}}},
		"counter.Make":    x.HostFunc[func(int) any](func(f x.CallFrame) { f.SetAny(0, &counterState{f.Int(0)}) }),
		"counter.UseAdd":  x.HostFunc[func(any, int)](func(f x.CallFrame) { f.Any(0).(*counterState).n += f.Int(1) }),
		"counter.UseRead": x.HostFunc[func(any) int](func(f x.CallFrame) { f.SetInt(0, f.Any(0).(*counterState).n) }),
		"counter.UsePair": x.HostFunc[func(any, int, int) (int, int)](func(f x.CallFrame) {
			n := f.Any(0).(*counterState).n
			f.SetInt(0, n+f.Int(1))
			f.SetInt(1, n+f.Int(2))
		}),
		"counter.UseUnused": x.HostFunc[func(any)](func(f x.CallFrame) { panic("unreachable") }),
	}
}

func TestNativeHandle(t *testing.T) {
	const src = `package main
import "counter"
type Child struct{ counter.Counter }
type Operator interface {Add(int); Read()int}
func deferred(c *Child){ defer c.Add(3); c.Add(2) }
func Apply() int {
	c:=&Child{}
	c.Start=5
	c.Add(2)
	if c.Read()!=7 { panic("lazy storage") }
	c.Add(c.Reset(20))
	if c.Read()!=21 {panic("early receiver lookup")}
	c.Twice(2)
	f:=c.Add
	f(1)
	(*counter.Counter).Add(&c.Counter,2)
	(*Child).Add(c,1)
	var op Operator=c
	op.Add(1)
	deferred(c)
	a,b:=c.Pair(3,5)
	return op.Read()+a+b
}
`
	b := counterHandles()
	p, err := compiler.Compile("main.go", src, b)
	if err != nil {
		t.Fatal(err)
	}
	data, err := x.MarshalEntryPoints(p, "Apply")
	if err != nil {
		t.Fatal(err)
	}
	names, err := x.BytecodeImports(data)
	if err != nil || slices.Contains(names, "counter.UseUnused") {
		t.Fatal(names, err)
	}
	delete(b, "counter.Counter")
	delete(b, "counter.Base")
	delete(b, "counter.UseUnused")
	q, err := (x.LoadOptions{}).LoadBytecode(data, b)
	if err != nil {
		t.Fatal(err)
	}
	for _, program := range []*x.Program{p, q} {
		if n := ixgotest.Invoke(t, ixgotest.New(t, program), "Apply").Int(); n != 113 {
			t.Fatal(n)
		}
	}
}

func TestInvalidNativeHandle(t *testing.T) {
	for _, tc := range []struct {
		label string
		h     x.NativeHandle
		want  string
	}{
		{"missing", x.NativeHandle{Methods: []x.NativeMethodSet{{Prefix: "Bad", Names: []string{"Read"}}}}, "BadRead"},
		{"embed", x.NativeHandle{Embed: "Unknown"}, "missing embedded"},
		{"embedded accessors", x.NativeHandle{Access: x.OptionalHandle, Embed: "Base"}, "own storage"},
		{"shadow accessors", x.NativeHandle{Access: x.OptionalHandle, Fields: []x.NativeField{{Name: "XgoAttach", Type: "int"}}}, "method names"},
		{"duplicate getter grant", x.NativeHandle{Access: x.OptionalHandle, Methods: []x.NativeMethodSet{{Interface: "View", Names: []string{"XgoNative", "XgoNative"}}}}, "duplicate native interface"},
		{"empty interface", x.NativeHandle{Methods: []x.NativeMethodSet{{Interface: "View"}}}, "invalid native interface"},
		{"duplicate setter", x.NativeHandle{Access: x.OptionalHandle, Methods: []x.NativeMethodSet{{Names: []string{"XgoAttach"}}}}, "duplicate"},
		{"cycle", x.NativeHandle{Embed: "Counter"}, "recursive"},
		{"field", x.NativeHandle{Fields: []x.NativeField{{Name: "Bad", Type: "_invalid"}}}, "_invalid"},
		{"private", x.NativeHandle{Methods: []x.NativeMethodSet{{Names: []string{"private"}}}}, "private"},
		{"conflict", x.NativeHandle{Fields: []x.NativeField{{Name: "Read", Type: "int"}}, Methods: []x.NativeMethodSet{{Prefix: "Use", Names: []string{"Read"}}}}, "duplicate"},
		{"wrongReceiver", x.NativeHandle{Methods: []x.NativeMethodSet{{Names: []string{"Make"}}}}, "first argument"},
		{"duplicate", x.NativeHandle{Methods: []x.NativeMethodSet{{Prefix: "Use", Names: []string{"Read", "Read"}}}}, "duplicate"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			b := counterHandles()
			b["counter.Counter"] = tc.h
			_, err := compiler.Compile("main.go", `package main; import "counter"; var _ *counter.Counter`, b)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatal(err)
			}
		})
	}
}

func TestNativeHandleAccessors(t *testing.T) {
	b := sharedCounterHandles()
	delete(b, "counter")
	b["counter.Counter"] = x.NativeHandle{Access: x.OptionalHandle, Methods: []x.NativeMethodSet{{Prefix: "Use", Names: []string{"Read"}}}}
	b["empty.Cell"] = x.NativeHandle{Access: x.OptionalHandle}
	p := ixgotest.Compile(t, `import ("counter"; "empty")
type Child struct { counter.Counter }
type Handle interface { XgoNative() any; XgoAttach(any) }
func run() bool {
	var nilCounter *counter.Counter
	if nilCounter.XgoNative()!=nil { return false }
	var c Child
	var emptyCell empty.Cell
	var h Handle = &c
	if h.XgoNative()!=nil { return false }
	set:=h.XgoAttach
	set(counter.Make(11))
	emptyCell.XgoAttach(h.XgoNative())
	read:=c.Read
	if c.Read()!=11 { return false }
	c.XgoAttach(counter.Make(22))
	if read()!=22 || c.Read()!=22 { return false }
	set(emptyCell.XgoNative())
	if c.Read()!=11 { return false }
	set(nil)
	return h.XgoNative()==nil
}
func bad() { var c *counter.Counter; c.XgoAttach(nil) }`, b)
	for _, name := range []string{"counter.Counter", "counter.Base", "empty.Cell"} {
		delete(b, name)
	}
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		ixgotest.CheckRun(t, prog)
		if _, err := ixgotest.Func(t, prog, "bad").Call(); err == nil {
			t.Fatal("nil setter did not panic")
		}
		var calls int
		for _, fn := range prog.ExplainPlan() {
			calls += fn.HostMethods
		}
		// Three direct uses and the method value's wrapper.
		if calls != 4 {
			t.Fatalf("expected 4 host method sites, got %d", calls)
		}
	}
}

func TestNativeHandleCallback(t *testing.T) {
	b := counterHandles()
	spec := b["counter.Counter"].(x.NativeHandle)
	spec.Methods[0].Names = append(spec.Methods[0].Names, "Update")
	b["counter.Counter"] = spec
	b["counter.UseUpdate"] = x.HostFunc[func(any, func(int) int)](func(f x.CallFrame) {
		state := f.Any(0).(*counterState)
		state.n = f.Callback(1)(x.Int(state.n))[0].Int()
	})
	p := ixgotest.Compile(t, `import "counter"
func Run() int {
	c := &counter.Counter{}
	c.Start = 3
	counter.UseUpdate(c.XgoNative(), func(v int) int {return v})
	c.Update(func(v int) int { return v+c.Read() })
	c.Update(func(v int) int { return v+1 })
	return c.Read()
}`, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		i := ixgotest.New(t, prog)
		var trace []string
		i.SetFuncHookFor([]string{"Read", "Update"}, nil, func(d x.DebugInfo) {
			trace = append(trace, d.Function)
		})
		if got := ixgotest.Invoke(t, i, "Run").Int(); got != 7 || strings.Join(trace, ",") != "Read,Update,Update,Read" {
			t.Fatal(got, trace)
		}
	}
}

func TestNativeHandleIsolation(t *testing.T) {
	b := counterHandles()
	env, err := x.NewHost(x.LoadOptions{}, b)
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(bindings x.Bindings) {
		spec := bindings["counter.Counter"].(x.NativeHandle)
		spec.Methods[0].Names[0] = "Broken"
		spec.Fields[0].Name = "Broken"
	}
	mutate(b)
	_, first, err := env.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	mutate(first)
	_, next, err := env.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	spec := next["counter.Counter"].(x.NativeHandle)
	if spec.Methods[0].Names[0] != "Add" || spec.Fields[0].Name != "Start" {
		t.Fatal(spec)
	}
}

func TestNativeHandleDeclarations(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{"func (*Counter) Read() int {return 0}", "Read"},
		{"func (*Counter) XgoNative() int {return 0}", "XgoNative"},
		{"func (Counter) XgoNative() any {return nil}", "XgoNative"},
		{"", "XgoNative"},
	} {
		b := counterHandles()
		b["counter"] = x.SourcePackage{"api.go": "package counter\n" + tc.source}
		_, err := compiler.Compile("main.go", `package main; import "counter"; func Run() int {return new(counter.Counter).Read()}`, b)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: want %q, got %v", tc.source, tc.want, err)
		}
	}
}

func sharedCounterHandles() x.Bindings {
	b := counterHandles()
	resolve := func(v any) *counterState { return v.(*counterState) }
	b["counter.UseAdd"] = x.BindCommandArg(resolve, func(s *counterState, n int) { s.n += n })
	b["counter.UseRead"] = x.BindGetter(resolve, func(s *counterState) int { return s.n })
	return b
}

func BenchmarkNativeHandle(b *testing.B) {
	const src = `import "counter"
var c counter.Counter
func run() int {
	start:=c.Read()
	for i:=0; i<64; i++ { c.Add(1) }
	return c.Read()-start
}
func read() int {
	sum:=0
	for i:=0; i<64; i++ { sum+=c.Read() }
	return sum
}`
	for kind, bindings := range map[string]x.Bindings{"Frame": counterHandles(), "Shared": sharedCounterHandles(), "Managed": managedCounterHandles()} {
		p := ixgotest.Compile(b, src, bindings)
		for _, fn := range []string{"run", "read"} {
			b.Run(kind+"/"+fn, func(b *testing.B) {
				i := ixgotest.New(b, p)
				f := ixgotest.Bind(b, i, fn)
				ixgotest.Call(b, f)
				b.ReportAllocs()
				for b.Loop() {
					v, err := f.Call()
					if err != nil || (fn == "run" && v.Int() != 64) || (fn == "read" && v.Int() != 0) {
						b.Fatal(v, err)
					}
				}
			})
		}
	}
}

func TestNativeHandleDispatch(t *testing.T) {
	t.Run("Frame", func(t *testing.T) { checkNativeHandleDispatch(t, counterHandles()) })
	t.Run("Shared", func(t *testing.T) { checkNativeHandleDispatch(t, sharedCounterHandles()) })
}

func checkNativeHandleDispatch(t *testing.T, b x.Bindings) {
	p := ixgotest.Compile(t, `import "counter"
var c counter.Counter
func run() int {
	c.Add(1)
	c.Add(2)
	return c.Read()
}`, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		total := 0
		for _, fn := range prog.ExplainPlan() {
			total += fn.HostMethods
		}
		if total != 3 {
			t.Fatalf("got %d native method calls: %+v", total, prog.ExplainPlan())
		}
		// A one-step budget forces the original frames. The same invocation
		// must complete at exactly the same point under every larger budget.
		run := func(limit int) int {
			f := ixgotest.Func(t, prog, "run")
			f.Budget = limit
			v, err := f.Call()
			rounds := 1
			for err == x.ErrBudget && rounds < 128 {
				v, err = f.Resume()
				rounds++
			}
			if err != nil || v.Int() != 3 {
				t.Fatalf("budget %d: %v, %v", limit, v, err)
			}
			return rounds
		}
		steps := run(1)
		for limit := 2; limit <= steps; limit++ {
			if n := run(limit); n != (steps+limit-1)/limit {
				t.Fatalf("budget %d: %d rounds for %d steps", limit, n, steps)
			}
		}
		i := ixgotest.New(t, prog)
		f := ixgotest.Bind(t, i, "run")
		ixgotest.Call(t, f)
		var reads int
		i.SetFuncHookFor([]string{"XgoNative"}, func(x.DebugInfo) { reads++ }, nil)
		if v := ixgotest.Call(t, f); v.Int() != 6 || reads != 3 {
			t.Fatal(v, reads)
		}
		i.SetFuncHookFor(nil, nil, nil)
		if v := ixgotest.Call(t, f); v.Int() != 9 || reads != 3 {
			t.Fatal(v, reads)
		}
	}
}

func TestNativeHandleQuery(t *testing.T) {
	type key int64
	type count int
	b := sharedCounterHandles()
	spec := b["counter.Counter"].(x.NativeHandle)
	spec.Methods[0].Names = append(spec.Methods[0].Names, "Clear", "Lookup")
	b["counter.Counter"] = spec
	resolve := func(v any) *counterState { return v.(*counterState) }
	b["counter.UseClear"] = x.BindCommand(resolve, func(s *counterState) { s.n = 0 })
	b["counter.UseLookup"] = x.BindQuery(resolve, func(s *counterState, k key) count {
		if k < 0 {
			panic("bad key")
		}
		return count(s.n + int(k))
	})
	p := ixgotest.Compile(t, `import "counter"
var c counter.Counter
func run(k int64) int {
	c.Clear()
	c.Add(4)
	return c.Lookup(k)+c.Read()
}`, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		f := ixgotest.Func(t, prog, "run")
		for _, limit := range []int{1, 1000} {
			f.Budget = limit
			v, err := f.Call(x.Int64(5))
			for err == x.ErrBudget {
				v, err = f.Resume()
			}
			if err != nil || v.Int() != 13 {
				t.Fatalf("budget %d: %v, %v", limit, v, err)
			}
		}
		if _, err := f.Call(x.Int64(-1)); err == nil || !strings.Contains(err.Error(), "bad key") {
			t.Fatalf("unexpected query error: %v", err)
		}
		if got := ixgotest.Call(t, f, x.Int64(7)); got.Int() != 15 {
			t.Fatal(got)
		}
	}
}

func TestNativeHandlePanic(t *testing.T) {
	b := counterHandles()
	b["counter.UseAdd"] = x.HostFunc[func(any, int)](func(f x.CallFrame) {
		if f.Int(1) < 0 {
			panic("failed add")
		}
		f.Any(0).(*counterState).n += f.Int(1)
	})
	p := ixgotest.Compile(t, `import "counter"
var c counter.Counter
func run(n int) int {
	c.Read()
	c.Add(n)
	return c.Read()
}`, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		i := ixgotest.New(t, prog)
		var stack []string
		i.SetUnhandledPanic(func(e x.PanicError) {
			for frame := range e.Frames() {
				stack = append(stack, frame.Function)
			}
		})
		f := ixgotest.Bind(t, i, "run")
		ixgotest.Call(t, f, x.Int(1))
		_, err := f.Call(x.Int(-1))
		if err == nil || !strings.Contains(err.Error(), "failed add") || strings.Join(stack, ",") != "Add,run" {
			t.Fatal(err, stack)
		}
		if got := ixgotest.Call(t, f, x.Int(2)).Int(); got != 3 {
			t.Fatal(got)
		}
	}
}

func TestNativeHandleCustomAccessor(t *testing.T) {
	b := counterHandles()
	b["counter"] = x.SourcePackage{"access.go": `package counter
func (c *Counter) XgoNative() any {
	if c==nil {return Make(-1)}
	c.Start++
	return Make(c.Start)
}`}
	p := ixgotest.Compile(t, `import "counter"
func run() bool {
	var nilCounter *counter.Counter
	var c counter.Counter
	return nilCounter.Read()==-1 && c.Read()==1 && c.Read()==2
}`, b)
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		for _, plan := range prog.ExplainPlan() {
			if plan.HostMethods != 0 {
				t.Fatal("custom accessor bypassed", plan)
			}
		}
		ixgotest.CheckRun(t, prog)
	}
}

func TestNativeHandleProjection(t *testing.T) {
	b := counterHandles()
	b["counter.Counter"] = x.NativeHandle{Methods: []x.NativeMethodSet{
		{Prefix: "Use", Interface: "shared", Names: []string{"Read"}},
		{Prefix: "Take", Interface: "shared", Unwrap: "raw", Names: []string{"Accept"}},
		{Prefix: "Use", Names: []string{"Add"}},
	}}
	b["counter.TakeAccept"] = x.HostFunc[func(any, any, int, any) int](func(f x.CallFrame) {
		f.SetInt(0, f.Any(0).(*counterState).n+f.Any(1).(int)+f.Int(2)+f.Any(3).(int))
	})
	b["counter"] = x.SourcePackage{"api.go": `package counter
type Public interface{ shared; Extra() int }
var Order int
func (p *Counter) XgoNative() any {
	Order=Order*10+1
	if p.native==nil {p.native=Make(5)}
	return p.native
}
func raw(v any) any {
	n:=v.(int)
	Order=Order*10+n
	return n*2
}
func Arg(n int) int {Order=Order*10+n;return n}
func (p *Counter) Extra() int{return 7}`}
	const source = `import "counter"
func Run()bool{
	c:=&counter.Counter{}
	c.Add(4)
	var v counter.Public=c
	if v.Read()!=9||v.Extra()!=7{return false}
	counter.Order=0
	n:=v.Accept(counter.Arg(2),4,counter.Arg(3))
	return n==23&&counter.Order==23123
}`
	p := ixgotest.Compile(t, source, b)
	_, err := compiler.Compile("main.go", `package main; import "counter"; func Bad(v counter.Public){v.Add(2)}`, b)
	if err == nil || !strings.Contains(err.Error(), "Add") {
		t.Fatal("leaked a concrete method", err)
	}
	delete(b, "counter.Counter")
	delete(b, "counter")
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		if !ixgotest.Call(t, ixgotest.Func(t, prog, "Run")).Bool() {
			t.Fatal("projection changed call order or argument values")
		}
	}
}

func TestInvalidNativeInterface(t *testing.T) {
	for _, name := range []string{"_", "bad.name", "Counter", "Base", "Make"} {
		b := counterHandles()
		spec := b["counter.Counter"].(x.NativeHandle)
		spec.Methods[0].Interface = name
		_, err := compiler.Compile("main.go", `package main; import "counter"; var _ counter.Counter`, b)
		if err == nil || !strings.Contains(err.Error(), "native interface") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestNativeHandleRecursiveInterface(t *testing.T) {
	b := x.Bindings{
		"graph": x.SourcePackage{"raw.go": `package graph
func raw(v any) any {if v==nil{return nil};return v.(Node).XgoNative()}`},
		"graph.Cursor": x.NativeHandle{Access: x.OptionalHandle, Methods: []x.NativeMethodSet{
			{Prefix: "Cursor", Unwrap: "raw", Inputs: []string{"Node"}, Names: []string{"Follow"}},
		}},
		"graph.Vertex": x.NativeHandle{Access: x.OptionalHandle, Methods: []x.NativeMethodSet{
			{Interface: "Node", Names: []string{"XgoNative"}},
			{Prefix: "Vertex", Interface: "Node", Unwrap: "raw", Inputs: []string{"Node"}, Names: []string{"Next"}},
			{Prefix: "Vertex", Names: []string{"Private"}},
		}},
		"graph.CursorFollow": x.HostFunc[func(any, any) bool](func(f x.CallFrame) { f.SetBool(0, f.Any(1) == 4) }),
		"graph.VertexNext": x.HostFunc[func(any, any) int](func(f x.CallFrame) {
			n, _ := f.Any(1).(int)
			f.SetInt(0, f.Any(0).(int)+n)
		}),
		"graph.VertexPrivate": x.HostFunc[func(any)](func(x.CallFrame) { panic("unused") }),
	}
	const src = `import "graph"
func run()bool{
	a,b:=new(graph.Vertex),new(graph.Vertex)
	a.XgoAttach(3)
	b.XgoAttach(4)
	var v graph.Node=a
	var other *graph.Vertex
	g:=v.Next
	return g(b)==7 && v.Next(nil)==3 && v.Next(other)==3 && new(graph.Cursor).Follow(b)
}`
	p := ixgotest.Compile(t, src, b)
	if _, err := compiler.Compile("main.go", `package main;import "graph"; func bad(n graph.Node){n.Private()}`, b); err == nil || !strings.Contains(err.Error(), "Private") {
		t.Fatal("ungranted method reached the script interface", err)
	}
	delete(b, "graph.Cursor")
	delete(b, "graph.Vertex")
	delete(b, "graph")
	for _, program := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		if !ixgotest.Call(t, ixgotest.Func(t, program, "run")).Bool() {
			t.Fatal("recursive interface lost identity")
		}
	}
}

func TestNativeCallbackProjection(t *testing.T) {
	var notify func(any)
	var peer any
	b := x.Bindings{
		"events.Node": x.NativeHandle{Access: x.OptionalHandle, Methods: []x.NativeMethodSet{
			{Interface: "Peer", Names: []string{"XgoNative"}},
			{Interface: "Peer", Prefix: "Use", Inputs: []string{"Peer"}, Names: []string{"Watch", "Visit"}},
		}},
		"events.UseWatch": x.HostFunc[func(any, func(any))](func(f x.CallFrame) {
			peer, notify = f.Any(0), x.HostListener(f, 1, x.Any)
		}),
		"events.UseVisit": x.HostFunc[func(any, func(int, any, any) bool) bool](func(f x.CallFrame) {
			cb := f.Callback(1)
			f.SetBool(0, cb == nil || cb(x.Int(23), x.Any(f.Any(0)), x.Any(nil))[0].Bool())
		}),
	}
	const src = `import "events"
var node events.Node
var hits int
func setup() bool {
	node.XgoAttach(&node)
	var p events.Peer=&node
	watch:=p.Watch
	watch(func(v events.Peer){
		if v==nil {hits++} else if v==&node && v.XgoNative()==&node {hits+=10} else {panic("wrong object")}
	})
	return p.Visit(nil) && p.Visit(func(i int, a,b events.Peer)bool{return a==p && b==nil && i==23})
}
func count() int {return hits}
func cancel(){node.Watch(nil)}
func typedNil() bool {
	var v *events.Node
	node.XgoAttach(v)
	return node.Visit(func(i int, a,b events.Peer)bool{return a!=nil && a==v && b==nil})
}
func bad(){node.XgoAttach(123);node.Visit(func(int,events.Peer,events.Peer)bool{return true})}
`
	p := ixgotest.Compile(t, src, b)
	delete(b, "events.Node")
	for _, prog := range []*x.Program{p, ixgotest.Rebind(t, p, b)} {
		i := ixgotest.New(t, prog)
		if !ixgotest.Invoke(t, i, "setup").Bool() || notify == nil {
			t.Fatal("callback not bound")
		}
		notify(nil)
		notify(peer)
		notify(peer)
		first := notify
		ixgotest.Invoke(t, ixgotest.New(t, prog), "setup")
		func() {
			defer func() {
				if v := recover(); !strings.Contains(fmt.Sprint(v), "events.Peer") {
					t.Fatalf("foreign peer: %v", v)
				}
			}()
			first(peer)
		}()
		if n := ixgotest.Invoke(t, i, "count").Int(); n != 21 {
			t.Fatal(n)
		}
		ixgotest.Invoke(t, i, "cancel")
		if notify != nil {
			t.Fatal("nil callback wrapped")
		}
		if !ixgotest.Invoke(t, i, "typedNil").Bool() {
			t.Fatal("lost typed nil")
		}
		if _, err := ixgotest.Bind(t, i, "bad").Call(); err == nil || !strings.Contains(err.Error(), "Peer") {
			t.Fatalf("invalid peer: %v", err)
		}
	}
}
