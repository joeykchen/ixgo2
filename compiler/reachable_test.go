package compiler_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	x "github.com/joeykchen/ixgo2/runtime"
)

func methodLibrary(n int) x.Bindings {
	var s strings.Builder
	s.WriteString("package ledger\ntype Account struct { Balance int }\n")
	for i := range n {
		fmt.Fprintf(&s, "func (a *Account) Add%d(v int) int { a.Balance += v + %d; return a.Balance }\n", i, i)
	}
	return x.Bindings{"example.org/ledger": x.SourcePackage{"ledger.go": s.String()}}
}

const useLedger = `package main
import "example.org/ledger"
func Run() int {
 var a ledger.Account
 a.Add0(1)
 a.Add1(2)
 return a.Add2(3)
}`

func BenchmarkCompileSourceMethods(b *testing.B) {
	for _, n := range []int{3, 384} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			benchmarkSourceMethods(b, methodLibrary(n), useLedger)
		})
	}
	b.Run("Boxed384", func(b *testing.B) {
		benchmarkSourceMethods(b, methodLibrary(384), useBoxedLedger)
	})
}

func BenchmarkCompileDirectMethods(b *testing.B) {
	const n = 384
	bindings := methodLibrary(n)
	for i := range n {
		key := fmt.Sprintf("example.org/ledger.(*Account).Add%d", i)
		bindings[key] = x.DirectMethod(func(c x.MethodCall) x.Value { return x.Int(c.Arg(0).Int()) })
	}
	b.Run("Imported", func(b *testing.B) { benchmarkSourceMethods(b, bindings, useLedger) })
	b.Run("Unused", func(b *testing.B) { benchmarkSourceMethods(b, bindings, "package main; func Run() int { return 42 }") })
}

func benchmarkSourceMethods(b *testing.B, bindings x.Bindings, source string) {
	b.ReportAllocs()
	var p *x.Program
	for b.Loop() {
		var err error
		p, err = compiler.Compile("main.go", source, bindings)
		if err != nil {
			b.Fatal(err)
		}
	}
	data, err := x.MarshalBytecode(p)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(len(data)), "image-B")
	data, err = x.MarshalEntryPoints(p, "Run")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(len(data)), "entry-B")
}

// Inspect the whole program before entry-point trimming can hide unused code.
func TestSourceBodyReachability(t *testing.T) {
	const source = `package lib
var Seed = base()
func base() int { return 1 }
func init() { Seed += bonus() }
func bonus() int { return 2 }
type Counter int
func (n Counter) Step() int { return int(n)+Seed }
func (n Counter) Next() int { return next(n) }
func next[T ~int](v T) int { return add(int(v)) }
func add(n int) int { return n+1 }
func Even(n int) int { if n==0{return 4};return odd(n-1) }
func odd(n int) int { if n==0{return 5};return Even(n-1) }
func doubler(n int)int{return n*2}
func Value() func(int)int{return doubler}
func Unused() int {return dead()}
func dead() int {return 7}
func linked() int {return 8}
`
	const root = `package main
 import ("lib"; "bridge"; _ "unsafe")
 //go:linkname local lib.linked
 func local() int
 func Run() int {
  var v interface{ Step() int } = lib.Counter(1)
  f:=lib.Counter.Next
  return v.Step()+f(2)+bridge.F(2)+lib.Value()(3)+local()
 }`
	b := x.Bindings{"lib": x.SourcePackage{"lib.go": source}, "bridge": x.SourcePackage{"bridge.go": `package bridge
 import "lib"
 var F=lib.Even`}}
	p, err := compiler.Compile("root.go", root, b)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range p.ExplainPlan() {
		if f.Name == "lib.Unused" || f.Name == "lib.dead" {
			t.Fatalf("emitted unreachable function %s", f.Name)
		}
	}
	checkRunAndReload(t, p, 25)
	for _, with := range []bool{false, true} {
		p, err := (compiler.Options{ExposeMethods: with}).CompileFiles(map[string]string{"root.go": `package main; import "lib"; func Run()int{return lib.Seed}`}, b)
		if err != nil {
			t.Fatal(err)
		}
		if p.HasFunction("lib.Unused") != with {
			t.Fatalf("ExposeMethods=%v lost symbol policy", with)
		}
		checkRunAndReload(t, p, 3)
	}
}

func checkRunAndReload(t *testing.T, p *x.Program, want int) {
	t.Helper()
	data, err := x.MarshalBytecode(p)
	if err != nil {
		t.Fatal(err)
	}
	q, err := x.LoadBytecode(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, prog := range []*x.Program{p, q} {
		i, err := prog.New()
		if err != nil {
			t.Fatal(err)
		}
		if v, err := i.CallOnce("Run"); err != nil || v.Int() != want {
			t.Fatalf("Run = %v, %v, want %d", v, err, want)
		}
	}
}

const useBoxedLedger = `package main
import "example.org/ledger"
type Manager struct { ledger.Account }
func box() any { return &Manager{} }
func Run() int {
 a := box()
 if _, ok := a.(interface{ Add0(int) int }); !ok { return -1 }
 if _, ok := a.(interface{ Add3(string) int }); ok { return -2 }
 f := a.(interface{ Add1(int) int }).Add1
 f(2)
 return a.(*Manager).Add2(4)
}`

func TestSourceMethodSelection(t *testing.T) {
	for _, source := range []string{useLedger, useBoxedLedger} {
		p, err := compiler.Compile("main.go", source, methodLibrary(384))
		if err != nil {
			t.Fatal(err)
		}
		// A bound method value has a wrapper with the same name.
		emitted := map[string]bool{}
		for _, f := range p.ExplainPlan() {
			if strings.HasPrefix(f.Name, "Add") {
				emitted[f.Name] = true
			}
		}
		if len(emitted) != 3 || !emitted["Add0"] || !emitted["Add1"] || !emitted["Add2"] {
			t.Fatalf("emitted %d methods, want Add0, Add1 and Add2", len(emitted))
		}
		checkRunAndReload(t, p, 9)
	}
}

func TestSingleMethodSelection(t *testing.T) {
	p, err := compiler.Compile("main.go", `package main
	type Base struct{ N int }
	func (b *Base) Read() int { return b.N }
	type Row struct{ Base }
	func (Row) Mark() {}
	type Hidden struct{ Base; Read func() int }
	func (Hidden) Mark() {}
	func read(v any) int {
		if r, ok := v.(interface{ Read() int }); ok { return r.Read() }
		return 0
	}
	func Run() int {
		r := Row{Base{42}}
		if read(r) != 0 || read(&Hidden{}) != 0 { return -1 }
		return read(&r)
	}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkRunAndReload(t, p, 42)
}

func TestReflectedSourceMethods(t *testing.T) {
	p, err := compiler.Compile("main.go", `package main
	import ("example.org/ledger"; "reflect")
	func Run() int {
		a := reflect.ValueOf(new(ledger.Account))
		m := a.MethodByName("Add2")
		return a.NumMethod() + int(m.Call([]reflect.Value{reflect.ValueOf(4)})[0].Int())
	}`, methodLibrary(3))
	if err != nil {
		t.Fatal(err)
	}
	checkRunAndReload(t, p, 9)
}

func TestTransitiveMethodSelection(t *testing.T) {
	const source = `package chain
	type Account[T any] struct { Value T }
	func(a Account[T]) Next() int {
		return any(entry(9)).(interface{ read() int }).read()
	}
	type entry int
	func (e entry) read() int {
		var p *Account[int]
		return int(e) + any(p).(interface{ Empty() int }).Empty()
	}
	func (p *Account[T]) Empty() int { if p==nil{return 1};return 0 }
	func (e entry) Skip() int { return unused() }
	func unused() int { return 123 }
	func Start() any { return &Account[int]{} }
	`
	p, err := compiler.Compile("main.go", `package main
	import "chain"
	func Run() int { return chain.Start().(interface{ Next() int }).Next() }`,
		x.Bindings{"chain": x.SourcePackage{"chain.go": source}})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range p.ExplainPlan() {
		if f.Name == "chain.unused" || f.Name == "Skip" {
			t.Fatal("retained", f.Name)
		}
	}
	checkRunAndReload(t, p, 10)
}

func TestUnusedSourceBodyStillChecked(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"return unknown", "undefined: unknown"},
		{"return true", "cannot use true"},
	} {
		b := x.Bindings{"lib": x.SourcePackage{"lib.go": "package lib;func Unused() int{" + tc.body + "}"}}
		if _, err := compiler.Compile("main.go", `package main; import _ "lib"`, b); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.body, err)
		}
	}
}

func TestDeferredSourceKeepsHostChecks(t *testing.T) {
	const root = `package main; import "lib"; func Run()int{return lib.Read()}`
	const src = `package lib; func Read()int{return 3};func Hidden()int{return 0}`
	b := x.Bindings{"lib": x.SourcePackage{"lib.go": src}}
	for _, v := range []any{nil, func(string) int { return 1 }} {
		b["lib.Hidden"] = v
		if _, err := compiler.Compile("root.go", root, b); err == nil {
			t.Errorf("accepted invalid override %T", v)
		}
	}
	delete(b, "lib.Hidden")
	r := compiler.NewRepl(b)
	if _, _, err := r.Eval(`import "lib"`); err != nil {
		t.Fatal(err)
	}
	if !r.Program().HasFunction("lib.Hidden") {
		t.Error("REPL lost an unused declaration")
	}
	if _, v, err := r.Eval("lib.Read()"); err != nil || len(v) != 2 || v[0] != 3 {
		t.Fatalf("read %v, %v", v, err)
	}
}
