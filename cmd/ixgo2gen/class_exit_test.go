//go:build !js && !wasip1

package main

import (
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

func TestGeneratedClassExits(t *testing.T) {
	files := exitFiles()
	files["host_test.go"] = `package host
import (
	"testing"
	"example.org/host/dynflow"
	rt "example.org/host/runtime"
)
func TestExits(t *testing.T) {
	h:= NewHost()
	rules:=h.Options.ScopedExits
	loader:=rt.NewHost()
    b:=loader.Bindings
    load:=loader.Options.ScopedExits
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
	testGeneratedHost(t, "host -runtime -hints rules.go", files)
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
