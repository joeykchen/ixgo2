package runtime_test

import (
	"testing"

	"github.com/joeykchen/ixgo2/compiler"
	"github.com/joeykchen/ixgo2/internal/ixgotest"
	x "github.com/joeykchen/ixgo2/runtime"
	"github.com/joeykchen/ixgo2/xgo"
)

func TestEnvIsolation(t *testing.T) {
	files := x.SourcePackage{"p.go": "package p; const N = 40"}
	var n int
	h := x.Bindings{"p": files, "inc": func() int { n++; return n }}
	env, err := x.NewEnv(x.LoadOptions{}, h)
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
	_, base := env.Snapshot()
	if _, ok := base["offset"]; ok {
		t.Fatal("modified base")
	}
	opt, b := compiler.FromEnv(ext)
	src := "package main; import \"p\"; func run()int{return p.N+inc()+offset()}"
	p, err := opt.CompileFiles(map[string]string{"a.go": src}, b)
	if err != nil {
		t.Fatal(err)
	}
	b["p"].(x.SourcePackage)["p.go"] = "invalid"
	delete(b, "offset")
	h2 := xgo.NewHost(ext)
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

func TestEnvConflicts(t *testing.T) {
	method := x.DirectMethod(func(x.MethodCall) x.Value { return x.Value{} })
	for _, b := range []x.Bindings{
		{"pkg.(*T).Add": method, "(*pkg.T).Add": method},
		{"f": x.HostSpec{}}, {"bad": x.Procedure{}}, {"": 1}, {"nil": nil},
	} {
		if _, err := x.NewEnv(x.LoadOptions{}, b); err == nil {
			t.Fatalf("accepted %v", b)
		}
	}
}

func TestEnvScopedExitOwnership(t *testing.T) {
	opts := x.LoadOptions{ScopedExits: []x.ScopedExit{{
		Scope: "scope", Exit: "pkg.(*T).Stop",
		Invoke: func(f func()) { f() },
		Method: func(x.MethodCall) x.Value { return x.Value{} },
	}}}
	env, err := x.NewEnv(opts)
	if err != nil {
		t.Fatal(err)
	}
	opts.ScopedExits[0].Scope = "changed"
	copy, bindings := env.Snapshot()
	if copy.ScopedExits[0].Scope != "scope" || len(bindings) != 0 {
		t.Fatal("retained input or published an implicit binding")
	}
	copy.ScopedExits[0].Scope = "changed"
	next, _ := compiler.FromEnv(env)
	if next.ScopedExits[0].Scope != "scope" {
		t.Fatal("build changed the environment")
	}
}
