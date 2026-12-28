package runtime_test

import (
	"bytes"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
)

func compileScoped(t testing.TB, opt compiler.Options, src string, bindings x.Bindings) *x.Program {
	t.Helper()
	n := len(bindings)
	p, err := opt.CompileFiles(map[string]string{"main.go": src}, bindings)
	if err != nil || len(bindings) != n {
		t.Fatal(err, bindings)
	}
	return p
}

func loadScoped(t *testing.T, opt compiler.Options, blob []byte, bindings x.Bindings) *x.Program {
	t.Helper()
	p, err := opt.LoadBytecode(blob, bindings)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestScopedExitGuards(t *testing.T) {
	const pkg = "example.org/control"
	const host = `package control
 type Node struct{}
 func (*Node) Done(n int){}
 func With(cb func()){}
 `
	const main = `package main
 import c "example.org/control"
 var writes int
 func end(p *c.Node,code int){p.Done(code)}
 func apply(scope func(func()), cb func()){ scope(cb) }
 func run()int{
   p:=new(c.Node)
   c.With(func(){end(p,17)})
   apply(c.With,func(){end(p,17)})
   c.With(func(){end(p,7)})
   c.With(func(){writes++;p.Done(17)})
   c.With(func(){p.Done(17);writes++})
   p=nil
   c.With(func(){p.Done(17)})
   return writes
 }
 `
	calls, methods := 0, 0
	spec := x.ScopedExit{
		Scope: pkg + ".With", Exit: pkg + ".(*Node).Done", Code: 17,
		Invoke: func(cb func()) { calls++; cb() },
		Method: func(x.MethodCall) x.Value { methods++; return x.Value{} },
	}
	opt := compiler.Options{ScopedExits: []x.ScopedExit{spec}}
	hosts := x.Bindings{pkg: x.SourcePackage{"node.go": host}}
	p := compileScoped(t, opt, main, hosts)
	blob := ixgotest.Marshal(t, p)
	check := func(i *x.Instance, want int) {
		t.Helper()
		calls, methods = 0, 0
		if n := ixgotest.Invoke(t, i, "run").Int(); n != 2 || calls != want || methods != want {
			t.Fatalf("writes %d scope %d methods %d, want 2, %d, %d", n, calls, methods, want, want)
		}
	}
	check(ixgotest.New(t, p), 4)
	i := ixgotest.New(t, p)
	i.SetDebug(func(x.DebugInfo) {})
	check(i, 6)
	i = ixgotest.New(t, p)
	i.SetPanic(func(*x.PanicInfo) {})
	check(i, 6)
	// Loading the same bytecode with explicit bindings must force real calls,
	// including when the supplied method is the original function value.
	for _, opts := range []compiler.Options{opt, {}} {
		override := x.Bindings{pkg + ".(*Node).Done": spec.Method}
		if opts.ScopedExits == nil {
			override[spec.Scope] = spec.Invoke
		}
		q := loadScoped(t, opts, blob, override)
		check(ixgotest.New(t, q), 6)
	}
	// Linking an override must not change call plans of earlier instances.
	check(ixgotest.New(t, p), 4)
	defaults := maps.Clone(hosts)
	defaults[spec.Scope], defaults[spec.Exit] = spec.Invoke, spec.Method
	bound := compiler.Options{ScopedExits: x.DefaultScopedExits(defaults, nil,
		x.ScopedExit{Scope: spec.Scope, Exit: spec.Exit, Code: spec.Code})}
	check(ixgotest.New(t, compileScoped(t, bound, main, defaults)), 4)
	check(ixgotest.New(t, loadScoped(t, bound, blob, defaults)), 4)
	delete(defaults, spec.Exit)
	if _, err := bound.LoadBytecode(blob, defaults); err == nil {
		t.Fatal("loading restored a removed method binding")
	}
	bad := spec
	bad.Exit = "(*" + pkg + ".Node).Done"
	if _, err := (compiler.Options{ScopedExits: []x.ScopedExit{bad}}).LoadBytecode(blob, hosts); err == nil {
		t.Fatal("accepted an invalid exit method")
	}
	hosts[pkg+".(*Node).Done"] = spec.Method
	explicit := compileScoped(t, opt, main, hosts)
	check(ixgotest.New(t, explicit), 6)
	spec.Scope, spec.Exit = pkg+".Other", pkg+".(*Node).Done"
	opt.ScopedExits = append(opt.ScopedExits, spec)
	if _, err := opt.LoadBytecode(blob, nil); err == nil {
		t.Fatal("duplicate exit")
	}
}

func TestScopedHostExit(t *testing.T) {
	t.Run("literal", func(t *testing.T) {
		testScopedHostExit(t, `func With(cb func()) {
			defer func(){ if v := recover(); v != nil && v != "done" { panic(v) } }()
			cb()
		}`)
	})
	t.Run("captured", func(t *testing.T) {
		testScopedHostExit(t, `func With(cb func()) {
			if cb == nil { return }
			returned := false
			defer func(){
				if !returned {
					if v := recover(); v != "done" { panic(v) }
				}
			}()
			cb()
			returned = true
		}`)
	})
}

func testScopedHostExit(t *testing.T, scope string) {
	const pkg = "example.org/control"
	const library = `package control
	type state struct { handle any }
	type Node struct { state }
	func (n *Node) Native() any {
		if n.handle == nil { n.handle = 42 }
		return n.handle
	}
	func (n *Node) Attached() bool { return n.handle != nil }
	func (n *Node) Stop(code int) { Exit(n.Native(), code) }
	`
	const src = `package main
	import c "example.org/control"
	type Task struct { c.Node }
	var writes int
	func (t *Task) leave() { c.With(func(){ t.Stop(17); writes++ }) }
	var task = new(Task)
	func repeat() {
		task.Native()
		// Exercise calls across VM polling boundaries.
		for i := 0; i < 5000; i++ { task.leave() }
	}
	func run() int {
		t := new(Task)
		t.Native()
		t.leave()
		c.With(func(){ t.Stop(17) })
		return writes
	}
	func fallback() int {
		t := new(Task)
		t.leave()
		if !t.Attached() { return -1 }
		c.With(func(){ t.Stop(18); writes++ })
		c.With(func(){ writes++; t.Stop(17) })
		c.With(func(){ defer func(){ writes++ }(); t.Stop(17) })
		return writes
	}
	func nilReceiver() (caught bool) {
		defer func(){ caught = recover() != nil }()
		var t *Task
		t.leave()
		return
	}
	func initOther() bool {
		t, other := new(Task), new(Task)
		t.Native()
		c.With(func(){ other.Native(); t.Stop(17) })
		return other.Attached()
	}
	`
	var calls int
	stop := x.HostFunc[func(any, int)](func(f x.CallFrame) {
		calls++
		if f.Int(1) == 17 {
			panic("done")
		}
	})
	spec := x.ScopedExit{Scope: pkg + ".With", Exit: pkg + ".Exit", Code: 17, Host: stop, Unconditional: true}
	opt := compiler.Options{ScopedExits: []x.ScopedExit{spec}}
	compile := func(decl string, extra x.Bindings) *x.Program {
		t.Helper()
		h := x.Bindings{pkg: x.SourcePackage{"control.go": library + scope + "\n" + decl}}
		maps.Copy(h, extra)
		return compileScoped(t, opt, src, h)
	}
	p := compile("", nil)
	blob := ixgotest.Marshal(t, p)
	check := func(t *testing.T, i *x.Instance, want int) {
		t.Helper()
		calls = 0
		if writes := ixgotest.Invoke(t, i, "run").Int(); writes != 0 || calls != want {
			t.Errorf("writes %d, host calls %d, want 0, %d", writes, calls, want)
		}
	}
	for _, tc := range []struct {
		name string
		p    *x.Program
	}{
		{"compiled", p},
		{"loaded", loadScoped(t, opt, blob, nil)},
		{"declared", compile("func Exit(any, int)", nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check(t, ixgotest.New(t, tc.p), 0)
			// Eliding the callback at With would still allocate a closure. Check
			// that the guard at the caller of leave avoids that allocation too.
			i := ixgotest.New(t, tc.p)
			i.SetFuncHookFor([]string{"run"}, func(x.DebugInfo) {}, nil)
			repeat := ixgotest.Bind(t, i, "repeat")
			if n := testing.AllocsPerRun(10, func() {
				if _, err := repeat.Call(); err != nil {
					t.Fatal(err)
				}
			}); n != 0 {
				t.Errorf("guarded wrapper allocated %g times per call", n)
			}
			calls = 0
			if writes := ixgotest.Run(t, tc.p, "fallback").Int(); writes != 3 || calls != 4 {
				t.Errorf("fallback writes %d, host calls %d, want 3, 4", writes, calls)
			}
			if !ixgotest.Run(t, tc.p, "nilReceiver").Bool() {
				t.Error("lost nil receiver panic")
			}
			if !ixgotest.Run(t, tc.p, "initOther").Bool() {
				t.Error("lost side effect on another captured receiver")
			}
		})
	}

	i := ixgotest.New(t, p)
	i.SetDebug(func(x.DebugInfo) {})
	check(t, i, 2)
	i.SetDebug(nil)
	i.SetPanic(func(*x.PanicInfo) {})
	check(t, i, 2)
	i.SetPanic(nil)
	i.SetFuncHook(func(x.DebugInfo) {}, nil)
	check(t, i, 2)
	for _, names := range [][]string{{"Native"}, {"Stop"}, {"With"}, {"With$1"}, {"leave$1", "run$1"}} {
		var events int
		i.SetFuncHookFor(names, func(x.DebugInfo) { events++ }, nil)
		check(t, i, 2)
		if events < 2 {
			t.Errorf("missing frame hooks for %v, got %d events", names, events)
		}
	}
	var runs int
	i.SetFuncHookFor([]string{"run"}, func(x.DebugInfo) { runs++ }, nil)
	check(t, i, 0)
	if runs != 1 {
		t.Fatalf("observed %d calls to run", runs)
	}
	i.SetFuncHook(nil, nil)
	check(t, i, 0)

	// Explicit bindings disable the contract even if the invoker is unchanged.
	override := x.Bindings{spec.Exit: stop}
	check(t, ixgotest.New(t, loadScoped(t, compiler.Options{}, blob, override)), 2)
	check(t, ixgotest.New(t, loadScoped(t, opt, blob, override)), 2)
	check(t, ixgotest.New(t, compile("", override)), 2)
	scopeCalls := 0
	override = x.Bindings{spec.Scope: func(func()) { scopeCalls++ }}
	check(t, ixgotest.New(t, loadScoped(t, opt, blob, override)), 2)
	check(t, ixgotest.New(t, compile("", override)), 0)
	if scopeCalls != 2 {
		t.Errorf("explicit scope called %d times, want 2", scopeCalls)
	}
	// Without the no-return guarantee only the final Stop may be elided.
	opt.ScopedExits[0].Unconditional = false
	check(t, ixgotest.New(t, loadScoped(t, opt, blob, nil)), 1)
}

// Two adapters can share a scope. An unrelated function with the
// same short name must still call its callback normally.
func TestScopedHostExitBindings(t *testing.T) {
	const lib = `package control
	type Node struct { Handle any }
	func (n *Node) Native() any { return n.Handle }
	func (n *Node) First() { A(n.Native(), 3) }
	func (n *Node) Second() { B(n.Native(), 3) }
	func With(cb func()) { cb() }
	`
	const src = `package main
	import "control"
	func With(cb func()){ cb() }
	func run(){
		n := &control.Node{Handle: 1}
		control.With(func(){ n.First() })
		control.With(func(){ n.Second() })
		With(func(){ n.First() })
		n.Handle = 2
		control.With(func(){ n.Second() })
		n.Handle = nil
		control.With(func(){ n.Second() })
	}
	`
	var a, b, calls int
	first := x.HostSpec{GoFunc: (func(any, int))(nil), Invoke: func(x.CallFrame) { a++ }}
	second := x.HostFunc[func(any, int)](func(x.CallFrame) { b++ })
	invoke := func(cb func()) { calls++; cb() }
	for _, tc := range []struct {
		name  string
		scope func(func())
	}{{"script", nil}, {"host", invoke}} {
		t.Run(tc.name, func(t *testing.T) {
			opt := compiler.Options{ScopedExits: []x.ScopedExit{
				{Scope: "control.With", Invoke: tc.scope, Exit: "control.A", Code: 3, Host: first},
				{Scope: "control.With", Invoke: tc.scope, Exit: "control.B", Code: 3, Host: second, Valid: func(v any) bool { return v == 1 }},
			}}
			p := compileScoped(t, opt, src, x.Bindings{"control": x.SourcePackage{"control.go": lib}})
			blob := ixgotest.Marshal(t, p)
			check := func(prog *x.Program, wantA, wantB int) {
				t.Helper()
				a, b, calls = 0, 0, 0
				ixgotest.Run(t, prog, "run")
				if a != wantA || b != wantB {
					t.Fatalf("host calls A=%d B=%d, want %d, %d", a, b, wantA, wantB)
				}
				// One A call uses main.With instead of control.With.
				if tc.scope != nil && calls != wantA+wantB-1 {
					t.Fatalf("scope called %d times, want %d", calls, wantA+wantB-1)
				}
			}
			check(p, 1, 2)
			check(loadScoped(t, opt, blob, nil), 1, 2)
			check(loadScoped(t, opt, blob, x.Bindings{"control.A": first}), 2, 2)
			check(loadScoped(t, opt, blob, x.Bindings{"control.With": invoke}), 2, 3)

			// Generated hosts keep their adapters installed. Check the current
			// implementations at every link, including bytecode reloads.
			const predicate = "helper.Accept"
			bindings := x.Bindings{
				"control":   x.SourcePackage{"control.go": lib},
				"control.A": first, "control.B": second,
				predicate: x.HostFunc[func()](func(x.CallFrame) {}),
			}
			if tc.scope != nil {
				bindings["control.With"] = tc.scope
			}
			rules := []x.ScopedExit{
				{Scope: "control.With", Exit: "control.A", Code: 3},
				{Scope: "control.With", Exit: "control.B", Code: 3, Valid: opt.ScopedExits[1].Valid},
			}
			defaults := func(b x.Bindings) compiler.Options {
				return compiler.Options{ScopedExits: x.DefaultScopedExits(b, []string{predicate}, rules...)}
			}
			opt = defaults(bindings)
			standard := compileScoped(t, opt, src, bindings)
			check(standard, 1, 2)
			if tc.scope == nil {
				// Only a default scope records evidence of its script implementation.
				check(loadScoped(t, opt, blob, bindings), 2, 3)
			}
			blob = ixgotest.Marshal(t, standard)
			check(loadScoped(t, opt, blob, bindings), 1, 2)
			if tc.scope == nil {
				// Reload without elision. Re-encoding preserves the original
				// source identity, never the current host's permissions.
				plain := loadScoped(t, compiler.Options{}, blob, bindings)
				check(plain, 2, 3)
				again := ixgotest.Marshal(t, plain)
				if !bytes.Equal(again, blob) {
					t.Fatal("scope metadata changed during reload")
				}
				runtime := maps.Clone(bindings)
				runtime["control"] = bindings["control"].(x.SourcePackage).Fingerprint()
				// A runtime specialized for this image can omit an unused sibling.
				rules = append(rules, x.ScopedExit{Scope: "control.With", Exit: "control.Unused", Code: 3})
				linked := defaults(runtime)
				check(loadScoped(t, linked, again, runtime), 1, 2)
				check(loadScoped(t, opt, again, runtime), 1, 2)
				linked.ScopedExits[1].Valid = nil
				check(loadScoped(t, linked, again, runtime), 1, 3)
				withoutDependency := compiler.Options{ScopedExits: x.DefaultScopedExits(runtime, nil, rules...)}
				check(loadScoped(t, withoutDependency, again, runtime), 2, 3)
				runtime["control"] = x.SourcePackage{"control.go": lib + "\n"}.Fingerprint()
				check(loadScoped(t, defaults(runtime), again, runtime), 2, 3)
				delete(runtime, "control")
				check(loadScoped(t, opt, again, runtime), 2, 3)
			}
			override := maps.Clone(bindings)
			override["control.A"] = x.HostFunc[func(any, int)](func(x.CallFrame) { a++ })
			partial := compileScoped(t, opt, src, override)
			check(partial, 2, 2)
			check(loadScoped(t, opt, blob, override), 2, 2)
			if tc.scope == nil {
				check(loadScoped(t, opt, ixgotest.Marshal(t, partial), bindings), 2, 2)
			}
			override = maps.Clone(bindings)
			override["control.With"] = func(cb func()) { calls++; cb() }
			check(compileScoped(t, opt, src, override), 2, 3)
			override = maps.Clone(bindings)
			delete(override, predicate)
			check(loadScoped(t, opt, blob, override), 2, 3)
			for _, path := range []string{"control", "helper"} {
				opt.Patches = map[string]x.SourcePackage{path: {"patch.go": "package " + path}}
				check(compileScoped(t, opt, src, bindings), 2, 3)
				check(loadScoped(t, opt, blob, bindings), 2, 3)
			}
			opt.Patches = nil
			files := bindings["control"].(x.SourcePackage)
			files["control.go"] = strings.Replace(lib, "{ cb() }", "{ Record(); cb() }", 1)
			bindings["control.Record"] = func() { calls++ }
			changed := compileScoped(t, opt, src, bindings)
			check(changed, 2, 3)
			if tc.scope == nil {
				// Restoring the original bindings cannot restore a script body
				// already embedded in the image.
				files["control.go"] = lib
				check(loadScoped(t, opt, ixgotest.Marshal(t, changed), bindings), 2, 3)
				if calls != 4 {
					t.Fatalf("reloaded scope recorded %d calls, want 4", calls)
				}
			}
		})
	}
}

func TestScopedExitConflicts(t *testing.T) {
	// Distinct closures can share an entry address.
	var scopes [2]func(func())
	for i := range scopes {
		scopes[i] = func(cb func()) {
			for range i {
				cb()
			}
		}
	}
	exit := x.HostFunc[func(any, int)](func(x.CallFrame) {})
	a := x.ScopedExit{Scope: "lib.With", Exit: "lib.A", Host: exit}
	b := x.ScopedExit{Scope: "lib.With", Exit: "lib.B", Host: exit, Invoke: scopes[0]}
	c := x.ScopedExit{Scope: "lib.With", Exit: "lib.C", Host: exit, Invoke: scopes[1]}
	d := x.ScopedExit{Scope: "lib.Other", Exit: "lib.With", Host: exit}
	for _, rules := range [][]x.ScopedExit{{a, b}, {b, a}, {b, c}, {a, d}, {d, a}, {b, b}} {
		opt := compiler.Options{ScopedExits: rules}
		_, err := opt.CompileFiles(map[string]string{"main.go": "package main"}, x.Bindings{"lib.With": scopes[0]})
		if err == nil || !strings.Contains(err.Error(), "scoped exit") {
			t.Errorf("conflict between %s and %s: %v", rules[0].Exit, rules[1].Exit, err)
		}
	}
}

// Each scope sees the same closure candidates but can elide only its own exit.
func TestScopedExitMultipleScopes(t *testing.T) {
	const library = `package control
	type Node struct{}
	func (*Node) Left(int) {}
	func (*Node) Right(int) {}
	func A(cb func()) { cb() }
	func B(cb func()) { cb() }
	func (n *Node) Forward(code int) { n.Right(code) }
	`
	const source = `package main
	import c "control"
	func forward(n *c.Node, code int) { n.Forward(code) }
	func run() {
		n := new(c.Node)
		left := func() { n.Left(7) }
		right := func() { forward(n, 11) }
		c.A(left)
		c.B(right)
		c.A(right)
		c.B(left)
		// Neither the other rule's code nor a non-tail forwarding call qualifies.
		c.B(func() { forward(n, 7) })
		c.B(func() { forward(n, 11); n.Left(7) })
	}
	`
	var calls string
	method := func(name string) x.DirectMethod {
		return func(x.MethodCall) x.Value { calls += name; return x.Value{} }
	}
	opt := compiler.Options{ScopedExits: []x.ScopedExit{
		{Scope: "control.A", Exit: "control.(*Node).Left", Code: 7, Method: method("L")},
		{Scope: "control.B", Exit: "control.(*Node).Right", Code: 11, Method: method("R")},
	}}
	p := compileScoped(t, opt, source, x.Bindings{"control": x.SourcePackage{"node.go": library}})
	for _, prog := range []*x.Program{p, loadScoped(t, opt, ixgotest.Marshal(t, p), nil)} {
		calls = ""
		ixgotest.Run(t, prog, "run")
		if calls != "RLRRL" {
			t.Fatalf("cross-scope calls = %q, want RL", calls)
		}
	}
}

// Keep the callback count fixed while adding independently bound exits.
// Half of the callbacks have no exit and must take the ordinary path.
func BenchmarkScopeLink(b *testing.B) {
	for _, n := range []int{1, 2, 24, 96} {
		b.Run(fmt.Sprintf("exits%d", n), func(b *testing.B) {
			lib := "package control\ntype Node struct{}\nfunc With(cb func()){cb()}\n"
			src := "package main\nimport c \"control\"\nfunc run(){n:=new(c.Node)\n"
			var opt compiler.Options
			for j := range n {
				lib += fmt.Sprintf("func (*Node) Leave%d(int) {}\n", j)
				opt.ScopedExits = append(opt.ScopedExits, x.ScopedExit{
					Scope: "control.With", Exit: fmt.Sprintf("control.(*Node).Leave%d", j), Code: j,
					Method: func(x.MethodCall) x.Value { return x.Value{} },
				})
			}
			for i := range 96 {
				src += fmt.Sprintf("c.With(func(){n.Leave%d(%d)})\n", i%n, i%n)
			}
			src += strings.Repeat("c.With(func(){if n==nil {panic(42)}})\n", 96) + "}\n"
			p := compileScoped(b, opt, src, x.Bindings{"control": x.SourcePackage{"c.go": lib}})
			data := ixgotest.Marshal(b, p)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := opt.LoadBytecode(data, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
