package main

import (
	"bytes"
	"regexp"
	"testing"

	"github.com/joeykchen/ixgo2/xgofront"
)

func generatedContract(t *testing.T, src []byte, key string) string {
	t.Helper()
	match := regexp.MustCompile(regexp.QuoteMeta(`"`+key+`"`) + `:\s*"(v1:adapter:[a-f0-9]{64})"`).FindSubmatch(src)
	if match == nil {
		t.Fatalf("missing %s contract:\n%s", key, src)
	}
	return string(match[1])
}

func TestBindingContracts(t *testing.T) {
	const path = "example.org/lib"
	imports := xgofront.Packages{path: checkPackage(t, path, `package lib
		func Read(any) error
		func More(rune)bool
		func Digit(rune)bool
		func Letter(rune)bool
		func Log(func(string))
		func Listen(func(int))
		type Output struct{}
		func (*Output) Send(target, data any)
	`, nil)}
	contract := func(name string, group packageBindings) string {
		t.Helper()
		group.Path = path
		m := manifest{archive: "api.zip", Package: "host", Bindings: []packageBindings{group}}
		src, err := m.generateBindings(imports, nil)
		if err != nil {
			t.Fatal(err)
		}
		return generatedContract(t, src, path+"."+name)
	}
	read := packageBindings{Names: []string{"Read"}}
	normal := contract("Read", read)
	read.NativeArgs = read.Names
	if native := contract("Read", read); native == normal {
		t.Fatal("native argument write-back did not change the contract")
	}
	send := func(forward ...string) string {
		return contract("XgoOutputSend", packageBindings{UnwrapAny: true, Objects: map[string]objectBinding{
			"Output": {Methods: []string{"Send"}, Forward: forward},
		}})
	}
	if send() == send("Send.data") || send("Send.target") == send("Send.data") {
		t.Fatal("forwarding a different argument did not change the contract")
	}
	extra := packageBindings{Names: []string{"More", "Digit", "Letter", "Log", "Listen"}}
	for _, name := range []string{"Digit", "Listen"} {
		if contract(name, extra) != contract(name, packageBindings{Names: []string{name}}) {
			t.Fatalf("unrelated grants changed the %s contract", name)
		}
	}
}

func TestPairPredicates(t *testing.T) {
	const path = "example.org/lib"
	imports := xgofront.Packages{path: checkPackage(t, path, `package lib
		type Input = any
		type Flag = bool
		type Answer bool
		type Object struct{}
		func Equal(a,b any) bool
		func Other(Input, interface{}) Flag
		func Invalid(a,b any) int
		func Convert(a,b any) Answer
		func Mixed(any,int) bool
		func TryEqual(any, any) (bool, error)
		func (*Object) Equal(a,b any) bool
	`, nil)}
	group := packageBindings{
		Path: path, Names: []string{"Equal", "Other", "Invalid", "Convert", "Mixed", "TryEqual"},
		Unwrap: "rawVal", Scalars: map[string]string{"Answer": "bool"},
		Objects: map[string]objectBinding{"Object": {Methods: []string{"Equal"}}},
	}
	generate := func(typed bool) ([]byte, error) {
		m := manifest{archive: "api.zip", Package: "host", Bindings: []packageBindings{group}}
		g := newGenerator()
		g.typedValues = typed
		return g.generateBindings(m, testIndex(imports), nil)
	}
	baseline, err := generate(false)
	if err != nil {
		t.Fatal(err)
	}
	rejectSource(t, string(baseline), "ixgo2.HostPredicate")
	inferred, err := generate(true)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(inferred), "ixgo2.HostPredicate(lib.Other)", "bool(lib.Convert(f.Any(0), f.Any(1)))")
	group.PairPredicates = []string{"Equal"}
	fast, err := generate(false)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(fast), "return XgoEqual(rawVal(a0), rawVal(a1))", "ixgo2.HostPredicate(lib.Equal)", "lib.Other(f.Any(0), f.Any(1))")
	if generatedContract(t, fast, path+".XgoEqual") != generatedContract(t, baseline, path+".XgoEqual") {
		t.Fatal("predicate changed the frame contract")
	}
	group.PairPredicates = []string{"Equal", "Other"}
	if explicit, err := generate(false); err != nil || !bytes.Equal(explicit, inferred) {
		t.Fatalf("inferred and explicit adapters differ: %v", err)
	}
	for _, name := range []string{"Missing", "Invalid", "Convert", "Mixed", "TryEqual", "Equal"} {
		group.PairPredicates = []string{name}
		if name == "Equal" {
			group.Unwrap = ""
		}
		for _, typed := range []bool{false, true} {
			if _, err := generate(typed); err == nil {
				t.Fatalf("invalid pair_predicates accepted: %s (typed=%v)", name, typed)
			}
		}
	}
}
