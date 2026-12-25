package compiler

import (
	"go/token"
	"go/types"
	"testing"

	"github.com/joeykchen/ixgo2/internal/engine"
	"github.com/joeykchen/ixgo2/internal/gofront"
	"github.com/joeykchen/ixgo2/runtime"
)

// Link discards unused keys. Check the emitted code before it gets there.
func TestMemoReceiverEmission(t *testing.T) {
	const src = `package main
type Box[T any] struct{ Value T }
func (b Box[T]) Get() T { return b.Value }
type Plain struct{ Value int }
func (b Plain) Get() int { return b.Value }
func Read() int { return Box[int]{3}.Get() + Plain{4}.Get() }`
	for _, tc := range []struct {
		name    string
		enabled bool
		code    *engine.Code
		want    bool
	}{
		{"disabled", false, &engine.Code{}, false},
		{"enabled", true, &engine.Code{}, engine.MemoEnabled},
		{"tracing", true, &engine.Code{Tracing: true}, false},
		{"finalizers", true, &engine.Code{Finalizers: true}, false},
		{"tracker", true, &engine.Code{Tracker: new(runtime.ExecutionTracker)}, false},
	} {
		p := tc.code
		p.Files, p.Names = token.NewFileSet(), map[string]engine.Reg{}
		files, err := gofront.ParseFiles(p.Files, "", map[string]string{"input.go": src})
		if err != nil {
			t.Fatal(err)
		}
		c := compilation{p: p, memoize: tc.enabled, funcs: map[types.Object]engine.Reg{}}
		if err := c.compileUnit(nil, types.NewPackage(scriptPath, "main"), files, unitBindings{}); err != nil {
			t.Fatal(err)
		}
		c.compileInstances()
		want := 0
		if tc.want {
			want = 2
		}
		if len(p.MemoFields) != want {
			t.Errorf("%s: got keys %v, want %d", tc.name, p.MemoFields, want)
		}
	}
}

func TestFinalizerImports(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      bool
	}{
		{"field", `import "runtime"
			type S struct{ SetFinalizer int }
			func run() int { _ = runtime.GOOS; return S{42}.SetFinalizer }`, false},
		{"blank", `import _ "runtime"
			func AddCleanup() int { return 42 }
			func run() int { return AddCleanup() }`, false},
		{"alias", `import rt "runtime"
			func run() int { f:=rt.SetFinalizer[int]; f(new(int),nil); return 42 }`, true},
		{"dot", `import . "runtime"
			func run() int { c:=AddCleanup(new(int),func(int){},1); c.Stop(); return 42 }`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, p := range programVariants(t, "package main\n"+tc.src) {
				if engine.CodeOf(p).Finalizers != tc.want {
					t.Fatalf("want Finalizers=%v", tc.want)
				}
				checkReferenceResult(t, p, 42)
			}
		})
	}
}

// The producer is already compiled when a dependency's patch is checked.
func TestFinalizerInPatch(t *testing.T) {
	hosts := runtime.Bindings{"lib": runtime.SourcePackage{"base.go": `package lib
		func New() *int { p:=new(int); *p=42; return p }`}}
	opt := Options{Patches: map[string]runtime.SourcePackage{"lib": {"patch.go": `package lib
		import rt "runtime"
		func Read() int { p:=New(); rt.SetFinalizer(p,nil); return *p }`}}}
	p, err := opt.CompileFiles(map[string]string{"main.go": `package main
		import "lib"
		func run() int { return lib.Read() }`}, hosts)
	if err != nil {
		t.Fatal(err)
	}
	checkReferenceResult(t, p, 42)
}

func TestReplFinalizerExpression(t *testing.T) {
	r := NewRepl(nil)
	for _, src := range []string{`import rt "runtime"`, `rt.SetFinalizer(new(int), nil)`} {
		if _, _, err := r.Eval(src); err != nil {
			t.Fatalf("%s: %v", src, err)
		}
	}
}
