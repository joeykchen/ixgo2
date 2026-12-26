package main

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/xgofront"
)

func TestLocalAdapters(t *testing.T) {
	const path = "example.org/stream"
	imports := xgofront.Packages{path: checkPackage(t, path, "package Stream; func Read(int) int", nil)}
	m := manifest{Package: "host", Bindings: []packageBindings{{Path: path, Names: []string{"Read"}, Adapters: []string{"events.go"}}}}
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
		"r0, r1 := Stream(f.Any(0), ixgenCallback0(f.Callback(1)), ixgo2.HostSlice[any](f, 2)...)",
		"f.SetInt(0, r0)",
		"f.SetBool(1, r1)",
	)
	rejectSource(t, src, "example.org/native", "hidden", "Method", "Owner")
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
		m := manifest{Package: "host", Bindings: []packageBindings{{Path: path, Names: []string{"Read"}, Adapters: []string{tc.file}}}}
		root := fstest.MapFS{tc.file: {Data: []byte(tc.src)}}
		if _, err := m.generateBindings(imports, root); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.src, err, tc.want)
		}
	}
}

func TestStaticHostAdapters(t *testing.T) {
	const path = "example.org/stream"
	imports := xgofront.Packages{path: checkPackage(t, path, "package Stream; func Read(int) int", nil)}
	m := manifest{archive: "api.zip", Package: "host", Bindings: []packageBindings{{
		Path: path, Names: []string{"Read"}, Adapters: []string{"bridge.go", "helpers.go"},
	}}}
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
		m := manifest{Package: "host", Bindings: []packageBindings{{
			Path: path, Names: []string{"Read"}, Adapters: []string{"bridge.go"},
		}}}
		src := `package host; import x "github.com/joeykchen/ixgo2/runtime"; ` + tc.decl
		root := fstest.MapFS{"bridge.go": {Data: []byte(src)}}
		if _, err := m.generateBindings(imports, root); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.decl, err, tc.want)
		}
	}
}
