package main

import (
	"bytes"
	"fmt"
	"regexp"
	"testing"

	"github.com/joeykchen/ixgo2/internal/ixgotest"
	"github.com/joeykchen/ixgo2/xgofront"
)

func generatedContract(t *testing.T, src []byte, key string) string {
	t.Helper()
	match := regexp.MustCompile(regexp.QuoteMeta(`"`+key+`"`) + `:\s*ixgenContractFingerprint\(0x([a-f0-9]{16})\)`).FindSubmatch(src)
	if match != nil {
		return string(match[1])
	}
	if match == nil {
		t.Fatalf("missing %s contract:\n%s", key, src)
	}
	return string(match[1])
}

func TestContractTable(t *testing.T) {
	for _, n := range []int{0, 1, 3, 31} {
		keys, revisions := make([]string, n), make([]uint64, n)
		var src bytes.Buffer
		for i := range n {
			keys[i] = fmt.Sprintf("example.org/pkg.F%02d", i)
			revisions[i] = uint64(i)
		}
		writeContractTable(&src, keys, revisions, true)
		fmt.Fprintf(&src, "func run() bool {m:=ixgenBuildContracts();return m!=nil && len(m)==%d", n)
		for _, key := range keys {
			fmt.Fprintf(&src, " && len(m[%q])==16", key)
		}
		if n != 0 {
			fmt.Fprintf(&src, " && ixgenContract(%q)==ixgenContractFingerprint(%d)", keys[n-1], n-1)
		}
		fmt.Fprintf(&src, " && ixgenContract(%q)==\"\"", "missing")
		src.WriteString("}")
		p := ixgotest.Compile(t, src.String(), nil)
		if got := ixgotest.Run(t, p, "run"); !got.Bool() {
			t.Fatalf("contract table check returned %v", got)
		}
	}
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
		m := newManifest("host", group)
		m.archive = "api.zip"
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

func TestResolvedGetters(t *testing.T) {
	const path = "example.org/lib"
	imports := xgofront.Packages{path: checkPackage(t, path, `package lib
		type Count int
		type Output struct{}
		func (*Output) Clear()
		func (*Output) Add(int)
		func (*Output) Size() int
		func (*Output) Count() Count
		func (*Output) Read(int) bool
		func (*Output) Raw() any
		func (*Output) Try() (int, bool)
	`, nil)}
	m := newManifest("host", packageBindings{
		Path: path, Scalars: map[string]string{"Count": "int"},
		Objects: map[string]objectBinding{"Output": {Resolve: "resolve", Methods: []string{"*"}}},
	})
	m.archive = "api.zip"
	src, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The direct getter keeps the historical frame contract.
	const old = "ad07f2c929ae59d4"
	if got := generatedContract(t, src, path+".XgoOutputSize"); got != old {
		t.Fatalf("getter changed frame contract to %q", got)
	}
	if bytes.Count(src, []byte("ixgo2.HostGetter[")) != 0 {
		t.Fatalf("resolved scalar getters should use shared bindings:\n%s", src)
	}
	wantSource(t, string(src), "ixgo2.BindGetter(resolve, (*lib.Output).Size)", "ixgo2.BindGetter(resolve, (*lib.Output).Count)")
	// A concrete resolver also enables shared command adapters.
	wantSource(t, string(src), "ixgo2.BindCommand(resolve, (*lib.Output).Clear)")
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
	m := newManifest("host", group)
	m.archive = "api.zip"
	got, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantSource(t, string(got), "return XgoEqual(rawVal(a0), rawVal(a1))", "ixgo2.HostPredicate(lib.Equal)", "ixgo2.HostPredicate(lib.Other)", "bool(lib.Convert(f.Any(0), f.Any(1)))")
	if bytes.Count(got, []byte("ixgo2.HostPredicate(")) != 2 {
		t.Fatalf("unexpected predicate adapters:\n%s", got)
	}
}
