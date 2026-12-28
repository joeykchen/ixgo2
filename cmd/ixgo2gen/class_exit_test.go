//go:build !js && !wasip1

package main

import (
	"go/ast"
	"os"
	"strings"
	"testing"
)

const exitFramework = `package flow
const XGoPackage = true
type Board struct{}
type Item struct{}
type Reason int
const Done Reason = 3
const Label = "done"
func Native() {}
func (*Board) Leave(r Reason) { if r == Done { panic(3) } }
func (*Item) Leave(r Reason) { if r == Done { panic(3) } }
func XGot_Board_Main(b interface{MainEntry()}, items ...interface{Main()}) {}
`

const exitScope = `package flow
import guard "example.org/host/internal/signal"
func Around(fn func()) {
	defer func(){ if v := recover(); v != nil && !guard.Done(v) { panic(v) } }()
	fn()
}
func Other(v any) bool { return guard.Other(v) }
`

func exitFiles() map[string]string {
	return map[string]string{
		"gox.mod":                  "xgo 1.8.0\nproject main.flow Board example.org/host/flow\nclass -embed *.item Item\n",
		"flow/flow.go":             exitFramework,
		"flow/scope.go":            exitScope,
		"internal/signal/guard.go": "package signal; func Done(v any) bool { return v == 3 }; func Other(v any) bool { return false }",
		"rules.go":                 "package host\n//ixgo:source scope.go\n//ixgo:scoped-exit Around Leave Done\n",
	}
}

const generatedExitTest = `package host
import (
	"testing"
	"example.org/host/dynflow"
	rt "example.org/host/runtime"
)
func TestExits(t *testing.T) {
	h:= NewHost()
	rules:=h.Options.ScopedExits
	loader:=rt.NewHost()
	opt,b,err:=loader.Snapshot()
    if err!=nil{t.Fatal(err)}
    load:=opt.ScopedExits
	if len(rules)!=2 || len(load)!=2 {t.Fatal("missing class exits")}
	var nilBoard *dynflow.Board
	for i, target:=range []any{new(dynflow.Board), new(dynflow.Work)} {
		if !rules[i].Valid(target) || !load[i].Valid(target) || !rules[i].Unconditional { t.Fatal("incorrect class guard",i) }
		if rules[i].Valid(nilBoard) || load[i].Valid(0) || rules[i].Host==nil || rules[i].Code!=3 || rules[i].Exit!=load[i].Exit || load[i].Scope!="example.org/host/flow.Around" {t.Fatal(rules[i])}
	}
	delete(b,load[0].Exit)
	if len(rt.ScopedExits(b))!=1 {t.Fatal("trimmed runtime needs only the remaining method")}
}
`

func TestGeneratedClassExits(t *testing.T) {
	files := exitFiles()
	files["host_test.go"] = generatedExitTest
	t.Run("explicit", func(t *testing.T) { testGeneratedHost(t, "host -runtime -hints rules.go", files) })
	t.Run("automatic", func(t *testing.T) {
		files := exitFiles()
		delete(files, "rules.go")
		files["host_test.go"] = generatedExitTest
		testGeneratedHost(t, "host -runtime", files)
	})
}

func TestDelegatedExit(t *testing.T) {
	const path = "example.org/host/flow/internal/dispatch"
	const dispatch = `package dispatch
type State struct{}
type reason string
const End = reason("end")
func (*State) Raise(){panic(End)}
func Raise(){panic(End)}
`
	const guard = `package signal
import "example.org/host/flow/internal/dispatch"
func Done(v any) bool {return v==dispatch.End}
func Other(v any) bool {return false}
`
	files := exitFiles()
	delete(files, "rules.go")
	files["go.mod"] = "module example.org/host\n\ngo 1.26.0\n"
	files["flow/internal/dispatch/exit.go"] = dispatch
	files["flow/internal/signal/guard.go"] = guard
	files["flow/scope.go"] = strings.Replace(exitScope, "host/internal", "host/flow/internal", 1)
	base := strings.Replace(exitFramework, "package flow", "package flow\nimport d \""+path+"\"\nvar state *d.State", 1)
	files["flow/flow.go"] = base
	t.Chdir(testModule(t, files))
	gen := generatorCommand("host", "-o", "flow/hostgen")
	for _, tc := range []struct {
		name, call, from, to string
		want                 bool
	}{
		{"method", "state.Raise()", "", "", true},
		{"package", "d.Raise()", "", "", true},
		{"different type", "state.Raise()", "panic(End)", `panic("end")`, false},
		{"effect", "state.Raise()", "panic(End)", "println(0); panic(End)", false},
		{"receiver effect", "new(d.State).Raise()", "", "", false},
		{"implicit dereference", "state.Raise()", "(*State)", "(State)", false},
		{"mutable", "state.Raise()", "const End", "var End", false},
		{"platform", "state.Raise()", "package dispatch", "//go:build js || !js\n\npackage dispatch", false},
		{"directive", "state.Raise()", "func (*State)", "//go:noinline\nfunc (*State)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for file, text := range map[string]string{
				"flow/flow.go":                   strings.ReplaceAll(base, "panic(3)", tc.call+"; return"),
				"flow/internal/dispatch/exit.go": strings.Replace(dispatch, tc.from, tc.to, 1),
			} {
				if err := os.WriteFile(file, []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := gen(); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile("flow/hostgen/bindings_gen.go")
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(data), "ixgo2.DefaultScopedExits("); got != tc.want {
				t.Errorf("inferred %t, want %t", got, tc.want)
			}
		})
	}
}

func TestExitFallback(t *testing.T) {
	if portableBody("exit_windows.go", &ast.File{}) || portableBody("guard_wasm.go", &ast.File{}) || !portableBody("exit.go", &ast.File{}) {
		t.Fatal("platform-specific method selected")
	}
	g := newGenerator()
	c := &classExport{exits: []classExit{{found: true, inferred: true, deps: []string{"missing"}}}}
	if err := c.emitExits(g); err != nil || strings.Contains(g.wrappers.String(), "DefaultScopedExits") {
		t.Fatal("failed to skip an unbound predicate", err)
	}
	c.exits[0].inferred = false
	if err := c.emitExits(newGenerator()); err == nil {
		t.Fatal("explicit missing predicate accepted")
	}
}

func TestScopedExitErrors(t *testing.T) {
	files := exitFiles()
	files["go.mod"] = "module example.org/host\n\ngo 1.26.0\n"
	dir := testModule(t, files)
	t.Chdir(dir)
	cmd := generatorCommand("host", "-pkg", "host", "-hints", "rules.go")
	for _, tc := range []struct{ rule, want string }{
		{"Around", "expected Scope Method Code"},
		{"Missing Leave Done", "selected source function"},
		{"Other Leave Done", "taking func()"},
		{"Around Miss Done", "bound method"},
		{"Around Leave Label", "typed int constant"},
		{"Around Leave Done\n//ixgo:scoped-exit Around Leave Done", "duplicate method"},
	} {
		if err := os.WriteFile("rules.go", []byte("package host\n//ixgo:source scope.go\n//ixgo:scoped-exit "+tc.rule+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := cmd(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.rule, err)
		}
	}
	if err := os.WriteFile("rules.go", []byte(files["rules.go"]), 0600); err != nil {
		t.Fatal(err)
	}
	if err := cmd(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("bindings_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(data), `ixgo2.DefaultScopedExits(b, []string{"example.org/host/internal/signal.Done"}`, "h.Options.ScopedExits = ScopedExits(h.Bindings)")
	for _, tc := range []struct{ body, want string }{
		{"Native(); fn()", "unresolved reference Native"},
		{"Other(1); fn()", "unsupported dependency Other"},
		{"count++; fn()", "variable dependency count"},
	} {
		src := strings.Replace(exitScope, "\n\tfn()", "\n\t"+tc.body, 1) + "\nvar count int\n"
		if err := os.WriteFile("flow/scope.go", []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
		if err := cmd(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.body, err)
		}
	}
}

func TestClassExitProof(t *testing.T) {
	const guard = "internal/signal/guard.go"
	const host = "flow/flow.go"
	const scope = "flow/scope.go"
	const shared = `package flow
const XGoPackage=true
type Reason int
const Done Reason=3
type policy struct{ field int }
func (p *policy) Leave(r Reason) { f:=p.field; if r==Done {panic(3)}; _=f }
type Board struct{ policy }
type Item struct{ policy }
func XGot_Board_Main(b interface{MainEntry()},items ...interface{Main()}){}
`
	files := exitFiles()
	delete(files, "rules.go")
	files[host] = shared
	files["go.mod"] = "module example.org/host\n\ngo 1.26.0\n"
	t.Chdir(testModule(t, files))
	gen := generatorCommand("host", "-pkg", "host")
	for _, tc := range []struct {
		name, file, from, to string
		want                 bool
	}{
		{"value promotion", host, "", "", true},
		{"inline predicate", scope, "!guard.Done(v)", "v != 3", true},
		{"wrong inline signal", scope, "!guard.Done(v)", "v != 42", false},
		{"wrong inline type", scope, "!guard.Done(v)", "v != int64(3)", false},
		{"wrong panic", scope, "panic(v)", "panic(0)", false},
		{"unrelated statement", scope, "defer func", "checked:=true;_=checked; defer func", false},
		{"native init", guard, "func Done", "func init(){}; func Done", true},
		{"generic helper", host, "type Reason", "func Identity[T any](x T)T{return x}; type Reason", true},
		{"tagged exit", host, "package flow", "//go:build wasm || !wasm\n\npackage flow", false},
		{"tagged predicate", guard, "package signal", "//go:build js || !js\n\npackage signal", false},
		{"optional flag", scope, "defer func(){ if v := recover(); v != nil && !guard.Done(v) { panic(v) } }()\n\tfn()", "if fn==nil{return}; ok:=false; defer func(){if !ok{ if v:=recover(); !guard.Done(v){panic(v)} }}(); fn(); ok=true", true},
		{"indirect receiver", host, "Item struct{ policy }", "Item struct{ *policy }", false},
		{"effect before signal", host, "f:=p.field", "p.field++; f:=p.field", false},
		{"shadowed panic", host, "type Reason", "func panic(any){}; type Reason", false},
		{"different receiver", host, "type Board", "func (*Item) Leave(r Reason){if r==Done{panic(4)}}; type Board", false},
		{"different type", guard, "return v == 3", "return v == int32(3)", false},
		{"mutable signal", guard, "func Done(v any) bool { return v == 3 }", "var sig=3; func Done(v any)bool{return v==sig}", false},
		{"predicate effects", guard, "return v == 3", "println(v); return v == 3", false},
		{"scope effects", scope, "defer func", "println(1); defer func", false},
		{"defer effects", scope, "if v :=", "println(2); if v :=", false},
		{"else effects", scope, "panic(v) }", "panic(v) } else { println(3) }", false},
		{"shadowed recover", scope, "func Around", "func recover()any{return nil}; func Around", false},
		{"callback before handler", scope, "defer func", "fn(); defer func", false},
		{"delayed callback", scope, "\n\tfn()", "\n\tgo fn()", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := strings.Replace(files[tc.file], tc.from, tc.to, 1)
			if tc.from != "" && src == files[tc.file] {
				t.Fatal("fixture mismatch")
			}
			if err := os.WriteFile(tc.file, []byte(src), 0600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.WriteFile(tc.file, []byte(files[tc.file]), 0600); err != nil {
					t.Error(err)
				}
			})
			if err := gen(); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile("bindings_gen.go")
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(data), "ixgo2.DefaultScopedExits("); got != tc.want {
				t.Errorf("inferred %t, want %t", got, tc.want)
			}
		})
	}
}
