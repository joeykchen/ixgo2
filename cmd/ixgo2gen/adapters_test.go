package main

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/xgofront"
)

func TestRuntimeBindingOwnership(t *testing.T) {
	const path = "example.org/stream"
	imports := xgofront.Packages{path: checkPackage(t, path, "package stream; func Read(int) int", nil)}
	for _, tc := range []struct {
		base            string
		adapter, cached bool
	}{{"", false, true}, {xgoLibrary, false, true}, {"example.org/base", false, false}, {"", true, false}} {
		m := newManifest("host", packageBindings{Path: path, Names: []string{"Read"}})
		m.archive, m.Base = "api.zip", tc.base
		if tc.adapter {
			m.Bindings[0].Adapters = []string{"bridge.go"}
		}
		files := fstest.MapFS{"runtime/bridge.go": {Data: []byte(`package runtime
import vm "github.com/joeykchen/ixgo2/runtime"
var Write = vm.HostFunc[func(int)](write)
`)}}
		g := newGenerator()
		g.splitRuntime("example.org/host/runtime")
		got, err := g.generateBindings(m, testIndex(imports), files)
		if err != nil {
			t.Fatal(err)
		}
		src := string(got)
		if strings.Contains(src, "ixgenBindings().Clone()") != tc.cached || strings.Contains(src, "h := ixgenPlayer") != tc.cached || strings.Contains(src, "bindings := Bindings()") == tc.cached || strings.Contains(src, ".Once") != tc.cached {
			t.Fatalf("unexpected ownership for base %q, local adapter %t", tc.base, tc.adapter)
		}
	}
}

func TestLocalAdapters(t *testing.T) {
	const path = "example.org/stream"
	imports := xgofront.Packages{path: checkPackage(t, path, "package Stream; func Read(int) int", nil)}
	m := newManifest("host", packageBindings{Path: path, Names: []string{"Read"}, Adapters: []string{"events.go"}})
	files := fstest.MapFS{"events.go": {Data: []byte(`package host
import "example.org/native"

type Owner struct{}
func (*Owner) Method(){}
func hidden(native.State){}
func Stream(v any, cb func(int, any), items ...any) (int, bool) {
	return native.Open(v, cb, items...)
}
`)}}
	got, err := m.generateBindings(imports, files)
	if err != nil {
		t.Fatal(err)
	}
	src := string(got)
	wantSource(t, src,
		`"example.org/stream.Stream"`, "GoFunc: Stream,",
		`"example.org/stream.Read": Stream1.Read,`,
		"r0, r1 := Stream(f.Any(0), ixgo2.HostListener2(f, 1, ixgo2.Int, ixgo2.Any), ixgo2.HostSlice[any](f, 2)...)",
		"f.SetInt(0, r0)",
		"f.SetBool(1, r1)",
	)
	rejectSource(t, src, "example.org/native", "hidden", "Method", "Owner")
}

func TestClassFactoryAdapterNames(t *testing.T) {
	m := newManifest("host", packageBindings{Path: "example.org/jobs", Adapters: []string{"bridge.go"}})
	m.classes = new(classExport)
	m.classes.lifecycle.Factory = "XgoNewPlan"
	for _, name := range []string{"XgoNewPlan", "XgoNewPlanEntry", "XgoNewPlanner"} {
		files := fstest.MapFS{"bridge.go": {Data: []byte("package host\nfunc " + name + "() {}")}}
		err := newGenerator().emitAdapters(m.Bindings[0], files, &m)
		if name == "XgoNewPlanner" {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "invalid host adapter "+name) {
			t.Errorf("adapter %s: %v", name, err)
		}
	}
}

func TestInvalidLocalAdapters(t *testing.T) {
	const path = "example.org/stream"
	imports := xgofront.Packages{path: checkPackage(t, path, "package stream; func Read(int) int", nil)}
	for _, tc := range []struct{ file, src, want string }{
		{"sub/adapter.go", "package host; func X()", "host Go filename"},
		{"bridge_test.go", "package host; func X()", "host Go filename"},
		{"adapter.go", "package other; func X()", "host package"},
		{"adapter.go", "package host; func hidden()", "no exported host functions"},
		{"adapter.go", "package host; func X(v Native)", "builtin types"},
		{"adapter.go", "package host; func X(v *int)", "unsupported parameter"},
		{"adapter.go", "package host; func X[T any](v T){}", "invalid host adapter"},
		{"adapter.go", "package host; func Bindings()", "invalid host adapter"},
		{"adapter.go", "package host; func Read(int) int", "duplicate binding"},
	} {
		m := newManifest("host", packageBindings{Path: path, Names: []string{"Read"}, Adapters: []string{tc.file}})
		root := fstest.MapFS{tc.file: {Data: []byte(tc.src)}}
		if _, err := m.generateBindings(imports, root); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.src, err, tc.want)
		}
	}
}

func TestStaticHostAdapters(t *testing.T) {
	const path = "example.org/stream"
	imports := xgofront.Packages{path: checkPackage(t, path, "package Stream; func Read(int) int", nil)}
	m := newManifest("host", packageBindings{
		Path: path, Names: []string{"Read"}, Adapters: []string{"bridge.go", "helpers.go"},
	})
	m.archive = "api.zip"
	root := fstest.MapFS{
		"bridge.go": {Data: []byte(`package host
import "github.com/joeykchen/ixgo2/runtime"
var Stream = runtime.HostFunc[func(any) any](func(f runtime.CallFrame) { f.SetAny(0, f.Any(0)) })
`)},
		"helpers.go": {Data: []byte(`package host
import (
	vm "github.com/joeykchen/ixgo2/runtime"
	ixgo2 "example.org/ixgo2"
)
var (
	Count, Data = vm.HostFunc[func(int) int](count), 42
	Load = vm.HostAsync[func(string) ([]byte,error)](load)
	Explicit vm.HostSpec = vm.HostFunc[func()](other)
	Unrelated = ixgo2.HostFunc[func()](other)
	Indirect = wrap(vm.HostFunc[func()](other))
	Literal = vm.HostSpec{}
	Other = vm.Other[func()](other)
	hidden = vm.HostFunc[func()](other)
)
func Wrapper() int { return Data }
`)},
	}
	got, err := m.generateBindings(imports, root)
	if err != nil {
		t.Fatal(err)
	}
	src := strings.Join(strings.Fields(string(got)), " ")
	wantSource(t, src,
		`"example.org/stream.Stream": Stream,`, `"example.org/stream.Count": Count,`, `"example.org/stream.Load": Load,`,
		`"example.org/stream.Wrapper": Wrapper,`, `"example.org/stream.Read": Stream1.Read,`,
	)
	for _, name := range []string{"Data", "Explicit", "Unrelated", "Indirect", "Literal", "Other", "hidden"} {
		if strings.Contains(src, path+"."+name) {
			t.Errorf("unexpected binding %s in %s", name, src)
		}
	}
	// Same public function type, but direct dispatch replaces an opaque
	// CallFrame.Any argument and result.
	root["bridge.go"].Data = []byte("package host; func Stream(v any)any{return v}")
	direct, err := m.generateBindings(imports, root)
	if err != nil {
		t.Fatal(err)
	}
	if generatedContract(t, got, path+".Stream") == generatedContract(t, direct, path+".Stream") {
		t.Fatal("direct and opaque adapters shared a contract")
	}
}

func TestAdapterContractImportAliases(t *testing.T) {
	const path = "example.org/stream"
	imports := xgofront.Packages{path: checkPackage(t, path, "package stream", nil)}
	m := newManifest("host", packageBindings{Path: path, Adapters: []string{"adapter.go"}})
	m.archive = "api.zip"
	contract := func(alias, randAlias, body string) string {
		t.Helper()
		src := strings.ReplaceAll(`package host
import ALIAS "github.com/joeykchen/ixgo2/runtime"
import `+randAlias+` "math/rand/v2"
var Stream = ALIAS.HostFunc[func(int) int](func(f ALIAS.CallFrame) {
	`+body+`
})`, "ALIAS", alias)
		got, err := m.generateBindings(imports, fstest.MapFS{"adapter.go": {Data: []byte(src)}})
		if err != nil {
			t.Fatal(err)
		}
		return generatedContract(t, got, path+".Stream")
	}
	// A local copy shadows vm. The path suffix v2 is not the name of rand.
	const body = "vm := f; vm.SetInt(0, rand.IntN(vm.Int(0)))"
	want := contract("rt", "rand", body)
	for _, alias := range []string{"vm", "v2"} {
		if got := contract(alias, "", body); got != want {
			t.Errorf("alias %q changed the contract: %q != %q", alias, got, want)
		}
	}
	if contract("rt", "rand", "vm := f; vm.SetInt(0, rand.IntN(vm.Int(0))+1)") == want {
		t.Fatal("adapter change missing from contract")
	}
}

func TestInvalidStaticHostAdapters(t *testing.T) {
	const path = "example.org/stream"
	imports := xgofront.Packages{path: checkPackage(t, path, "package stream; func Read(int) int", nil)}
	for _, tc := range []struct{ decl, want string }{
		{"var Read = x.HostFunc[func()](invoke)", "duplicate binding"},
		{"var Bindings = x.HostFunc[func()](invoke)", "invalid host adapter"},
		{"var Call = x.HostFunc[func(State)](invoke)", "builtin types"},
		{"var Alias = x.HostFunc[func()]", "no exported host functions"},
		{"var Typed x.HostSpec = x.HostFunc[func()](invoke)", "no exported host functions"},
		{"var Call = x.HostFunc[func()](invoke); func Call() {}", "redeclared"},
	} {
		m := newManifest("host", packageBindings{
			Path: path, Names: []string{"Read"}, Adapters: []string{"bridge.go"},
		})
		src := `package host; import x "github.com/joeykchen/ixgo2/runtime"; ` + tc.decl
		root := fstest.MapFS{"bridge.go": {Data: []byte(src)}}
		if _, err := m.generateBindings(imports, root); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.decl, err, tc.want)
		}
	}
}
