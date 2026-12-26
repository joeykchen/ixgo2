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
        func Equal(a,b any) bool
        func Other(a,b any) bool
        func Invalid(a,b any) int
    `, nil)}
	group := packageBindings{Path: path, Names: []string{"Equal", "Other", "Invalid"}, Unwrap: "rawVal"}
	generate := func() ([]byte, error) {
		m := manifest{archive: "api.zip", Package: "host", Bindings: []packageBindings{group}}
		return m.generateBindings(imports, nil)
	}
	baseline, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	group.PairPredicates = []string{"Equal"}
	fast, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(fast), "return XgoEqual(rawVal(a0), rawVal(a1))", "ixgo2.HostPredicate(lib.Equal)", "lib.Other(f.Any(0), f.Any(1))")
	if generatedContract(t, fast, path+".XgoEqual") != generatedContract(t, baseline, path+".XgoEqual") {
		t.Fatal("predicate changed the frame contract")
	}
	for _, name := range []string{"Missing", "Invalid", "Equal"} {
		group.PairPredicates = []string{name}
		if name == "Equal" {
			group.Unwrap = ""
		}
		if _, err := generate(); err == nil {
			t.Fatalf("invalid pair_predicates accepted: %s", name)
		}
	}
}

func TestInferredPairPredicates(t *testing.T) {
	const path = "example.org/infer"
	imports := xgofront.Packages{path: checkPackage(t, path, `package infer
        type Input = any
        type Flag = bool
        type Answer bool
        type Object struct{}
        func Equal(Input, interface{}) Flag
        func Other(a,b any) bool
        func Convert(a,b any) Answer
        func Mixed(any,int) bool
        func (*Object) Equal(a,b any) bool
    `, nil)}
	group := packageBindings{Path: path, Names: []string{"Equal", "Other", "Convert", "Mixed"}, Unwrap: "raw", Scalars: map[string]string{"Answer": "bool"}, Objects: map[string]objectBinding{"Object": {Methods: []string{"Equal"}}}}
	generate := func(typed bool) ([]byte, error) {
		g := newGenerator()
		g.typedValues = typed
		return g.generateBindings(manifest{archive: "api.zip", Package: "host", Bindings: []packageBindings{group}}, testIndex(imports), nil)
	}
	ordinary, err := generate(false)
	if err != nil {
		t.Fatal(err)
	}
	inferred, err := generate(true)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(inferred), "ixgo2.HostPredicate(infer.Equal)", "ixgo2.HostPredicate(infer.Other)", "return XgoEqual(raw(a0), raw(a1))", "bool(infer.Convert(f.Any(0), f.Any(1)))")
	wantSource(t, string(ordinary), "infer.Equal(f.Any(0), f.Any(1))")
	group.PairPredicates = []string{"Equal", "Other"}
	explicit, err := generate(false)
	if err != nil || !bytes.Equal(explicit, inferred) {
		t.Fatalf("inferred and explicit adapters differ: %v", err)
	}
	group.PairPredicates = []string{"Convert"}
	if _, err := generate(true); err == nil {
		t.Fatal("accepted converted predicate")
	}
}
