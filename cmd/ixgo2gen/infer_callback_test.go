//go:build !js && !wasip1

package main

import (
	"os"
	"strings"
	"testing"
)

func TestScriptCommands(t *testing.T) {
	files := exitFiles()
	files["go.mod"] = "module example.org/host\n\ngo 1.26.0\n"
	files["flow/actions.go"] = `package flow
var counter int
func Apply(n int, ready func() bool, run func()) {
	if run == nil || nil == ready {return}
	for range n { if (ready)(){run()} }
}
func Retain(f func()){ Register(f); f() }
func Register(f func()) {}
func Async(f func()) {go f()}
func Fork(f func()){go Native();f()}
func Late(f func()){defer f()}
func Store(f func()){ other:=f; other() }
func Captured(f func()) { func(){f()}() }
func Shadow(f func()) { { f:=func(){}; f() } }
func TestOnly(f func()) { if f!=nil {return} }
func NeedBoth(f,g func()){ f() }
func Local(f func()) {counter++; f()}
func LocalResult(n int, f func(int)int) int {counter++;if f==nil{return -1};return f(n)}
func Twice(f func()){ counter++; f();f() }
func Loop(n int,f func()){ counter++;for range n{ f() } }
func Again(f func()){a: f();counter++;if counter<2{goto a}}
func Escapes(f func()){ saved=f; f() }
var saved func()
func Scope(f func()){counter++; defer f()}
func PrivateUse(f func()) {f();private()}
func private() {}
func Param(f func(int)) {f(1)}
func Result(f func()) int {f(); return 3}
func Hidden(f func()) {f()}
//go:noinline
func Compiled(f func()){f()}
`
	files["flow/local.go"] = "//go:build !ignore\n\npackage flow\nfunc Platform(f func()){counter++;f()}"
	files["flow/picked.go"] = `package flow
func Picked() { /* explicit selection */ }
func OtherBlock(f func()){f()}
`
	files["extra/api.go"] = "package extra;func Execute(fn func()){ fn() }"
	files["rules.go"] = "package host\n//ixgo:exclude Hidden\n//ixgo:source Picked\n//ixgo:scoped-exit Around Leave Done\n"
	dir := testModule(t, files)
	t.Chdir(dir)
	if err := generatorCommand("host", "-pkg", "host", "-hints", "rules.go")("--", "./extra"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("bindings_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	wantSource(t, src, "/* explicit selection */")
	wantSource(t, src, "func Around(fn func())", "func Apply(n int, ready func() bool, run func())", "func Picked()",
		"func Execute(fn func())", "func Param(f func(int))", "func Result(f func()) int", "func Late(f func())")
	rejectSource(t, src, "func Hidden(", "example.org/host/flow.Hidden", "example.org/host/internal/signal.Other")
	for _, name := range strings.Fields("Retain Register Async Fork Store Captured Shadow TestOnly NeedBoth Local PrivateUse Compiled OtherBlock Twice Loop Again Escapes Platform") {
		wantSource(t, src, "example.org/host/flow."+name)
	}
	once := strings.Fields("Local LocalResult PrivateUse Scope")
	if n := strings.Count(src, "ixgo2.EffectCallbackOnce"); n != len(once) {
		t.Fatalf("got %d single-use adapters:\n%s", n, src)
	}
	for _, name := range once {
		_, s, ok := strings.Cut(src, "example.org/host/flow."+name+"\"")
		prefix, _, found := strings.Cut(s, "Invoke:")
		if !ok || !found || !strings.Contains(prefix, "ixgo2.EffectCallbackOnce") {
			t.Errorf("%s: missing synchronous adapter", name)
		}
	}
}

// An omitted sibling can turn a call into a completely different operation
// even when the projected source type-checks in isolation.
func TestProjectedCommandBuiltins(t *testing.T) {
	files := exitFiles()
	files["go.mod"] = "module example.org/host\n\ngo 1.26.0\n"
	files["flow/private.go"] = `package flow
func recover() any { return 1 }
var println = func(...any){}
const true = false
type string = int
type local struct{}
func (local) len() int {return 0}
`
	files["flow/actions.go"] = `package flow
func Recover(fn func()){ _ = recover(); fn() }
func Print(fn func()){ println(1); fn() }
func Truth(fn func()){ if true {fn()} }
func Cast(fn func()){ _=string(42); fn() }
func Local(fn func()){ println:=false; if !println {fn()} }
func Safe(fn func()){ if len("x")>0 {fn()} }
`
	delete(files, "rules.go")
	t.Chdir(testModule(t, files))
	if err := generatorCommand("host", "-pkg", "host")(); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile("bindings_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range strings.Fields("Recover Print Truth Cast Around") {
		wantSource(t, string(src), "example.org/host/flow."+name)
	}
	wantSource(t, string(src), "func Safe(fn func())", "func Local(fn func())")
}

func TestDelegatedActionFactory(t *testing.T) {
	files := exitFiles()
	delete(files, "rules.go")
	files["flow/tasks.go"] = `package flow
import "example.org/host/flow/internal/tasks"
func Each(n int, f func()) {tasks.Loop(n, f, tasks.Start())}
func Counts() (int, int) {return tasks.Starts, tasks.Calls}
`
	files["flow/internal/tasks/tasks.go"] = `package tasks
var Starts, Calls int
func Start() func() {Starts++; return func(){Calls++}}
func Loop(n int, run, tick func()) {
	if run == nil {return}
	for range n { run(); tick() }
}
`
	files["host_test.go"] = `package host
import (
	"testing"
	"example.org/host/flow"
	"example.org/host/flow/hostgen"
)
func TestActions(t *testing.T) {
	if _,native:=hostgen.Bindings()["example.org/host/flow.Each"]; native { t.Fatal("native loop") }
	p,err:=hostgen.NewHost().Compile(map[string][]byte{"main.xgo":[]byte("import \"example.org/host/flow\"\nflow.Each(0,nil)\nflow.Each(3,func(){})")})
	if err!=nil { t.Fatal(err) }
	if _,err:=p.RunMain();err!=nil {t.Fatal(err)}
	if starts,calls:=flow.Counts();starts!=2||calls!=3 { t.Fatal(starts,calls) }
}
`
	testGeneratedHost(t, "host -o flow/hostgen", files)
}

func TestDelegatedCommands(t *testing.T) {
	files := exitFiles()
	delete(files, "rules.go")
	files["go.mod"] = "module example.org/host\n\ngo 1.26.0\n"
	files["flow/entry.go"] = `package flow
import ops "example.org/host/flow/internal/actions"
func Each(n int, fn func()) { ops.Loop(n, fn, ops.Tick) }
func Session(n int, fn func()) { ops.Loop(n, fn, ops.Begin()) }
func WithArgs(n int, fn func()) { ops.Loop(n, fn, ops.WithCount(n)) }
func Collide(n int, yield func()) { ops.Loop(n, yield, ops.Begin()) }
func Direct(f func()) {
	// Keep this comment in the projected source.
	f()
}
func Wait(__xgo_autoclosure_ready func()bool){ ops.Await(__xgo_autoclosure_ready, ops.Tick) }
func WithGuard(f func()){ ops.Guard(f) }
func Saved(f func()) { ops.Save(f) }
func Go(f func()) { ops.Async(f) }
func Affects(f func()) { ops.Loop(ops.Next(), f, ops.Tick) }
func Captures(f func()) { ops.Capture(f) }
func Rebound(f func()) { ops.Rebind(f) }
func Shadow(n int, f func()) { ops.Shadow(n, f) }
func Mutable(f func()) { ops.Invoke(f, ops.Mutable) }
func Extra(f func()) { ops.Guard(f); ops.Tick() }
func Directive(f func()) { ops.Native(f) }
func Platform(f func()) { ops.Target(f) }
func Indirect(f func()) { ops.Indirect(f) }
func Swap(f,g func()){ ops.Pair(g, f) }
func Duplicate(f func()){ ops.Pair(f, f) }
`
	files["flow/internal/actions/actions.go"] = `package actions
var saved, Mutable func()
func Loop(count int, body, yield func()) { if body == nil {return}; for range count {body();yield()} }
func Await(check func()bool, step func()){ for !check(){step()} }
func Tick() {}
func Begin() func() {return Tick}
func WithCount(n int) func() {return Tick}
func Next() int {return 3}
func Guard(body func()){ if body==nil{return}; Tick(); defer Tick(); body() }
func Save(body func()){ saved=body }
func Async(body func()){go body()}
func Capture(body func()){func(){body()}()}
func Rebind(body func()){body=Tick;body()}
func Shadow(count int, body func()){n:=count+1; for range n {body()} }
func Invoke(body, other func()){body();other()}
//go:noinline
func Native(body func()){body()}
func Indirect(body func()){private();body()}
func private(){}
func Pair(a,b func()){a();b()}
`
	files["flow/internal/actions/target.go"] = "//go:build js || !js\n\npackage actions\nfunc Target(body func()){body()}"
	files["flow/target.go"] = `//go:build js || !js

package flow
import ops "example.org/host/flow/internal/actions"
func Tagged(f func()) { ops.Guard(f) }
`
	t.Chdir(testModule(t, files))
	if err := generatorCommand("host", "-o", "flow/hostgen")(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("flow/hostgen/bindings_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	wantSource(t, src, "func Direct(f func())", "// Keep this comment in the projected source.")
	wantSource(t, src, "func Each(n int, fn func())", "func Wait(__xgo_autoclosure_ready func()", "func WithGuard(f func())", "ops.Tick()", "example.org/host/flow/internal/actions.Tick")
	rejectSource(t, src, "example.org/host/flow/internal/actions.Loop", "example.org/host/flow/internal/actions.Next", "example.org/host/flow/internal/actions.Guard")
	wantSource(t, src, "func Session(n int, fn func())", "yield := ops.Begin()", "example.org/host/flow/internal/actions.Begin")
	rejectSource(t, src, "ops.Begin()()", "example.org/host/flow/internal/actions.WithCount")
	for _, name := range strings.Fields("Saved Go Affects Captures Rebound Shadow Mutable Extra Directive Platform Indirect Swap Duplicate Tagged WithArgs Collide") {
		wantSource(t, src, "example.org/host/flow."+name)
	}
	// A sibling with a similar name cannot import flow/internal/actions.
	if err := generatorCommand("host", "-o", "flow2")(); err != nil {
		t.Fatal(err)
	}
	outside, err := os.ReadFile("flow2/bindings_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(outside), "example.org/host/flow.Session", "example.org/host/flow.Each")
	rejectSource(t, string(outside), "example.org/host/flow/internal/actions")
}
