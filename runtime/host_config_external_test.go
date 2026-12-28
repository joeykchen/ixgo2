package runtime_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
)

func TestHostIsolation(t *testing.T) {
	files := x.SourcePackage{"p.go": "package p; const N = 40"}
	var n int
	h := x.Bindings{"p": files, "inc": func() int { n++; return n }}
	env, err := x.NewHost(x.LoadOptions{}, h)
	if err != nil {
		t.Fatal(err)
	}
	delete(h, "inc")
	files["p.go"] = "invalid"
	ext, err := env.With(x.Bindings{"offset": func() int { return 1 }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = env.With(x.Bindings{"inc": func() int { return 0 }}); err == nil {
		t.Fatal("duplicate accepted")
	}
	_, base, err := env.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := base["offset"]; ok {
		t.Fatal("modified base")
	}
	opt, b, err := compiler.FromHost(ext)
	if err != nil {
		t.Fatal(err)
	}
	src := "package main; import \"p\"; func run()int{return p.N+inc()+offset()}"
	p, err := opt.CompileFiles(map[string]string{"a.go": src}, b)
	if err != nil {
		t.Fatal(err)
	}
	b["p"].(x.SourcePackage)["p.go"] = "invalid"
	delete(b, "offset")
	h2, err := xgo.NewHost(ext)
	if err != nil {
		t.Fatal(err)
	}
	q, err := h2.Compile(map[string][]byte{"a.xgo": []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := ext.LoadBytecode(ixgotest.Marshal(t, p))
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range []*x.Program{p, q, loaded} {
		if got := ixgotest.Run(t, v, "run").Int(); got != 42+i {
			t.Fatal(got)
		}
	}
}

func TestHostConflicts(t *testing.T) {
	// The lexically first failure wins even if the map visits a different
	// invalid key before reaching the duplicate.
	for range 16 {
		_, err := x.NewHost(x.LoadOptions{}, x.Bindings{"a": 1}, x.Bindings{"z": nil, "a": 2, "b": nil})
		if err == nil || !strings.Contains(err.Error(), `duplicate binding "a"`) {
			t.Fatalf("unexpected first error: %v", err)
		}
	}
	method := x.DirectMethod(func(x.MethodCall) x.Value { return x.Value{} })
	// Invalid method names participate in the usual lexical error order.
	_, err := x.NewHost(x.LoadOptions{}, x.Bindings{"pkg.T.Add": method}, x.Bindings{
		"a": nil, "(pkg.T).Add": method, "pkg.(T).Add": method,
	})
	if err == nil || !strings.Contains(err.Error(), "invalid method binding \"(pkg.T).Add\"") {
		t.Fatalf("unexpected method error: %v", err)
	}
	for _, b := range []x.Bindings{
		{"pkg.(*T).Add": method, "(*pkg.T).Add": method},
		{"f": x.HostSpec{}}, {"bad": x.Procedure{}}, {"": 1}, {"nil": nil},
	} {
		if _, err := x.NewHost(x.LoadOptions{}, b); err == nil {
			t.Fatalf("accepted %v", b)
		}
	}
}

func TestHostValueAdapters(t *testing.T) {
	type ID uint64
	type position struct{ X ID }
	type opaque struct{ n int }
	type empty struct{}
	type embedded struct{ ID }
	type dynamic struct{ X any }
	type nested struct{ X []int }

	pack := func(v opaque) any { return v.n }
	unpack := func(n any) opaque { return opaque{n.(int)} }
	const key = "example.org/p.Value"
	base, err := x.NewHost(x.LoadOptions{}, x.Bindings{
		"example.org/p.Position": x.RecordType[position](),
		"example.org/p.Raw":      x.WrappedType[opaque](nil, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []any{
		x.WrappedType[int](nil, nil), x.WrappedType[struct{ X int }](nil, nil),
		x.WrappedType[opaque](pack, nil), x.WrappedType[opaque](nil, unpack),
		x.RecordType[*position](), x.RecordType[empty](), x.RecordType[embedded](),
		x.RecordType[opaque](), x.RecordType[dynamic](), x.RecordType[nested](),
	} {
		if _, err := base.With(x.Bindings{key: bad}); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%#v: %v", bad, err)
		}
	}
	// Two independent source packages may register the same Go type.
	// Resolve ambiguity only among the bindings the program actually uses.
	env, err := base.With(x.Bindings{
		"example.org/q":       x.SourcePackage{"q.go": "package q; type Entry struct{native any}; func New() Entry { return Entry{42} }"},
		"example.org/q.Entry": x.WrappedType[opaque](pack, unpack),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, ext, err := env.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	p := ixgotest.Compile(t, `import "example.org/q"; func value() any {return q.New()}`, ext)
	loaded, err := env.LoadBytecode(ixgotest.Marshal(t, p))
	if err != nil {
		t.Fatal(err)
	}
	if got := ixgotest.Run(t, loaded, "value").Interface(); got != (opaque{42}) {
		t.Fatal(got)
	}
	_, bindings, err := base.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(bindings) != 2 {
		t.Fatal("failed extensions changed the base")
	}
}

func TestHostScopedExitOwnership(t *testing.T) {
	opts := x.LoadOptions{ScopedExits: []x.ScopedExit{{
		Scope: "scope", Exit: "pkg.(*T).Stop",
		Invoke: func(f func()) { f() },
		Method: func(x.MethodCall) x.Value { return x.Value{} },
	}}}
	env, err := x.NewHost(opts)
	if err != nil {
		t.Fatal(err)
	}
	opts.ScopedExits[0].Scope = "changed"
	copy, bindings, err := env.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if copy.ScopedExits[0].Scope != "scope" || len(bindings) != 0 {
		t.Fatal("retained input or published an implicit binding")
	}
	copy.ScopedExits[0].Scope = "changed"
	next, _, err := compiler.FromHost(env)
	if err != nil {
		t.Fatal(err)
	}
	if next.ScopedExits[0].Scope != "scope" {
		t.Fatal("build changed the environment")
	}
}

func TestHostAdapterErrorsReachCompilers(t *testing.T) {
	host := x.Host{}
	host.Extensions = []x.ExtensionSpec{{PackagePath: "example.org/missing"}}
	if _, b, err := compiler.FromHost(host); err == nil || b != nil {
		t.Fatal("Go compiler accepted partial adapter settings", b, err)
	}
	if h, err := xgo.NewHost(host); err == nil || h.Bindings != nil {
		t.Fatal("XGo compiler accepted partial adapter settings", h.Bindings, err)
	}
}

func TestHostWithIsolatesSettings(t *testing.T) {
	parent := x.Host{Entries: []string{"main"}}
	parent.Extensions = []x.ExtensionSpec{{PackagePath: "example.org/lib", Bindings: func() x.Bindings { return nil }}}
	parent.Contracts = map[string]uint64{"f": 1}
	child, err := parent.With(x.Bindings{"f": func() {}})
	if err != nil {
		t.Fatal(err)
	}
	clear(child.Entries)
	clear(child.Extensions)
	clear(child.Contracts)
	if parent.Entries[0] != "main" || parent.Extensions[0].PackagePath != "example.org/lib" || parent.Contracts["f"] != 1 {
		t.Fatal("With retained editable host settings")
	}
}

func TestHostTarget(t *testing.T) {
	for _, target := range []string{"js/wasm", "linux/amd64"} {
		player := x.Host{Target: target, Entries: []string{"main"}}
		opt, b, err := compiler.FromHost(player)
		if err != nil {
			t.Fatal(err)
		}
		goCode, err := opt.CompileFiles(map[string]string{"main.go": "package main;func main(){}"}, b)
		if err != nil {
			t.Fatal(err)
		}
		source, err := xgo.NewHost(player)
		if err != nil {
			t.Fatal(err)
		}
		files, err := source.ReadFiles(fstest.MapFS{
			"main.xgo":            {Data: []byte("if platform()!=42 { panic(0) }")},
			"main_js_wasm.go":     {Data: []byte("package main;func platform()int{return 42}")},
			"main_linux_amd64.go": {Data: []byte("package main;func platform()int{return 42}")},
		})
		name := "main_" + strings.ReplaceAll(target, "/", "_") + ".go"
		if err != nil || len(files) != 2 || files[name] == nil {
			t.Fatal(target, files, err)
		}
		xgoCode, err := source.Compile(files)
		if err != nil {
			t.Fatal(err)
		}
		for _, prog := range []*x.Program{goCode, xgoCode} {
			pub, err := x.Publish(prog, player)
			if err != nil || pub.Manifest.Target != target {
				t.Fatal(pub.Manifest.Target, err)
			}
		}
	}
	for _, target := range []string{"/", "linux", "js/wasm/arm", "invalid/arch"} {
		h := x.Host{Target: target}
		h.Registrations = []func(x.Bindings){func(x.Bindings) { t.Fatal("invalid target reached registration") }}
		if _, err := xgo.NewHost(h); err == nil {
			t.Fatal("accepted target", target)
		}
	}
}
