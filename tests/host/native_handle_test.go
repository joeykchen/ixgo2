package host_test

import (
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
		"counter.Counter": x.NativeHandle{Embed: "Base", Fields: []x.NativeField{{Name: "Start", Type: "int"}}, Prefix: "Use", Methods: []string{"Add", "Read", "Pair", "Unused"}},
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
		{"missing", x.NativeHandle{Prefix: "Bad", Methods: []string{"Read"}}, "BadRead"},
		{"embed", x.NativeHandle{Embed: "Unknown"}, "missing embedded"},
		{"cycle", x.NativeHandle{Embed: "Counter"}, "recursive"},
		{"field", x.NativeHandle{Fields: []x.NativeField{{Name: "Bad", Type: "_invalid"}}}, "_invalid"},
		{"private", x.NativeHandle{Methods: []string{"private"}}, "private"},
		{"conflict", x.NativeHandle{Fields: []x.NativeField{{Name: "Read", Type: "int"}}, Prefix: "Use", Methods: []string{"Read"}}, "duplicate"},
		{"wrongReceiver", x.NativeHandle{Methods: []string{"Make"}}, "first argument"},
		{"duplicate", x.NativeHandle{Prefix: "Use", Methods: []string{"Read", "Read"}}, "duplicate"},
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

func TestNativeHandleCallback(t *testing.T) {
	b := counterHandles()
	spec := b["counter.Counter"].(x.NativeHandle)
	spec.Methods = append(spec.Methods, "Update")
	b["counter.Counter"] = spec
	b["counter.UseUpdate"] = x.HostFunc[func(any, func(int) int)](func(f x.CallFrame) {
		state := f.Any(0).(*counterState)
		state.n = f.Callback(1)(x.Int(state.n))[0].Int()
	})
	p := ixgotest.Compile(t, `import "counter"
func Run() int {
	c := &counter.Counter{}
	c.Start = 3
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
	env, err := x.NewEnv(x.LoadOptions{}, b)
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(bindings x.Bindings) {
		spec := bindings["counter.Counter"].(x.NativeHandle)
		spec.Methods[0] = "Broken"
		spec.Fields[0].Name = "Broken"
	}
	mutate(b)
	_, first := env.Snapshot()
	mutate(first)
	_, next := env.Snapshot()
	spec := next["counter.Counter"].(x.NativeHandle)
	if spec.Methods[0] != "Add" || spec.Fields[0].Name != "Start" {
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
