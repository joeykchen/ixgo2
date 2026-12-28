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
	match := regexp.MustCompile(regexp.QuoteMeta(`"`+key+`"`) + `,\s*0x([a-f0-9]{16})\}`).FindSubmatch(src)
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
			revisions[i] = uint64(i + 1)
		}
		writeContractTable(&src, keys, revisions)
		fmt.Fprintf(&src, "func run() bool {n:=0; for k,v:=range BindingContracts {n++; if BindingContract(k)!=v || v!=uint64(n) {return false}};return n==%d", n)
		for i, key := range keys {
			fmt.Fprintf(&src, " && BindingContract(%q)==%d", key, i+1)
		}
		src.WriteString(" && BindingContract(\"missing\")==0 && BindingContract(\"\")==0}")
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
	// A changed resolver changes the actual generated receiver adapter.
	m.Bindings[0].Objects["Output"] = objectBinding{Resolve: "other", Methods: []string{"*"}}
	next, err := m.generateBindings(imports, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Size", "Clear", "Add"} {
		key := path + ".XgoOutput" + name
		if generatedContract(t, src, key) == generatedContract(t, next, key) {
			t.Errorf("missing resolver identity in %s", key)
		}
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

func TestCachedTableSelection(t *testing.T) {
	generate := func(cached bool, keep int) []byte {
		t.Helper()
		g := newGenerator()
		g.cacheBindings = cached
		g.contracts = map[string]bindingContract{}
		for i := range 20 {
			fmt.Fprintf(&g.calls, "\"K%d\": ixgo2.BindCommand(resolve, (*Book).M%d),\n", i, i)
		}
		if keep < 20 {
			g.image.Hosts = map[string]bool{}
			for i := range keep {
				g.image.Hosts[fmt.Sprintf("K%d", i)] = true
			}
		}
		out, err := g.source("host", "")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	plain := generate(false, 20)
	rejectSource(t, string(plain), "ixgenStore")
	for _, n := range []int{20, 16, 1, 0} {
		out := generate(true, n)
		if n < 16 {
			rejectSource(t, string(out), "ixgenStore")
		} else {
			wantSource(t, string(out), fmt.Sprintf("make(ixgo2.Bindings, %d)", n), "func ixgenStore(")
			if got := bytes.Count(out, []byte("ixgenStore(ixgenTable,")); got != n {
				t.Fatalf("got %d stores, want %d", got, n)
			}
		}
		for i := range n {
			key := fmt.Sprintf("K%d", i)
			if generatedContract(t, out, key) != generatedContract(t, plain, key) {
				t.Fatalf("%s contract changed in table of size %d", key, n)
			}
		}
		rejectSource(t, string(out), fmt.Sprintf(`"K%d"`, n))
	}
}
